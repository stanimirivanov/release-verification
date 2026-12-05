package benchmark_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

const (
	rankingRequired = "required"
	rankingLowRisk  = "a-low-risk"
	rankingHighRisk = "z-high-risk"
	rankingEnv      = "runner"
	rankingOwner    = "fixture-owner"
)

var rankingChecks = []string{rankingRequired, rankingLowRisk, rankingHighRisk}

func TestBenchmarkScoresCalibratedArgusRanking(t *testing.T) {
	decisions := decisionFixtureBinary(t)
	scheduler := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if scheduler == "" {
		t.Fatal("set RV_ARGUS_ORDERED_SCHEDULE to the reviewed local scheduler for this fixture")
	}
	private, projection := calibratedRankingIntake(t)
	var sealed struct {
		Split             json.RawMessage
		Archives          []json.RawMessage
		PolicyEnrollments []struct {
			Episode    string
			Enrollment json.RawMessage
		}
	}
	decodeRankingFixture(t, projection, &sealed)
	var split struct {
		HoldoutSealed bool
		Groups        []struct {
			Split    string
			Episodes []decisionEpisodeFixture
		}
	}
	decodeRankingFixture(t, sealed.Split, &split)
	if !split.HoldoutSealed {
		t.Fatal("the ranking fixture needs the sealed intake projection")
	}
	var target decisionEpisodeFixture
	history := map[string]decisionEpisodeFixture{}
	holdout := map[string]bool{}
	for _, group := range split.Groups {
		for _, episode := range group.Episodes {
			if group.Split == "holdout" {
				if target.ID == "" {
					target = episode
				}
				holdout[episode.ID] = true
			} else {
				history[episode.ID] = episode
			}
		}
	}
	if len(target.History) != 24 || len(holdout) != 6 {
		t.Fatalf("expected 24 prior controls and 6 holdout episodes, got %d and %d", len(target.History), len(holdout))
	}
	controls := map[string]fixtureControl{}
	for _, archive := range sealed.Archives {
		id := benchmarkEpisodeID(t, archive)
		if holdout[id] {
			t.Fatal("holdout archive leaked into the sealed projection")
		}
		controls[id] = fixtureControlIdentity(t, archive)
	}
	var policies []json.RawMessage
	for _, pin := range sealed.PolicyEnrollments {
		var enrolled struct {
			Lineage struct{ EnrolledAt time.Time }
		}
		decodeRankingFixture(t, pin.Enrollment, &enrolled)
		policy := rankingPolicy(pin.Episode, enrolled.Lineage.EnrolledAt)
		if pin.Episode == target.ID {
			policies = append(policies, calibratedRankingPolicy(t, decisions, projection, policy,
				fixtureControlIdentity(t, pin.Enrollment), target, history, controls))
		} else {
			policies = append(policies, decisionFixtureJSON(t, policy))
		}
	}
	args, frozenDir := freezeIntakeArgs(t, projection, policies, map[string]any{
		"executable": scheduler, "sha256": fixtureDigest(string(readFixtureFile(t, scheduler))),
		"producerRevision": reviewedSchedulerRevision, "timeoutMilliseconds": 2000,
		"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1",
	})
	if err := benchmark.Run(args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	freeze := readFixtureFile(t, filepath.Join(frozenDir, "freeze.json"))
	assertCalibratedRankingSchedule(t, freeze, target.ID)

	// Only scoring gets the holdout control archives and paid runtimes.
	var retained struct {
		Episodes []struct {
			ID                 string
			Archive, PaidCosts json.RawMessage
		}
	}
	decodeRankingFixture(t, private, &retained)
	var archives, costs []json.RawMessage
	for _, episode := range retained.Episodes {
		if holdout[episode.ID] {
			archives = append(archives, episode.Archive)
			costs = append(costs, episode.PaidCosts)
		}
	}
	scoreInput := map[string]any{"freeze": json.RawMessage(freeze), "split": sealed.Split, "archives": archives, "costs": costs,
		"freezeSHA256":     strings.TrimSpace(string(readFixtureFile(t, filepath.Join(frozenDir, "freeze.sha256")))),
		"independentPairs": []map[string]string{{"pair": intakePerfeng + " → " + intakeArgus, "source": intakeReference}}}
	var score bytes.Buffer
	if err := benchmark.Run(offlineScorecardArgs(t, scoreInput), strings.NewReader(""), &score); err != nil {
		t.Fatal(err)
	}
	assertCalibratedRankingScore(t, score.Bytes(), target.ID)
}

func calibratedRankingIntake(t *testing.T) (private, projection json.RawMessage) {
	t.Helper()
	root := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	scenario := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "ranking-fixture"}}
	var receipts []registration.Receipt
	var eligible []map[string]any
	for _, check := range rankingChecks {
		receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
			ID: check, Owner: rankingOwner, Provider: intakePerfeng, Consumer: intakeArgus, Target: "catalog",
			ConsumerRevision: sha("a"), Assertion: check, AssertionRevision: sha("b"), Runner: "ranking-fixture",
			Disclosure: registration.Disclosure{Audience: []string{"fixture-benchmark-owner"}, Fields: []string{"outcome"}},
		}}
		receipts = append(receipts, receipt)
		eligible = append(eligible, map[string]any{"registrationIdentity": receipt.Identity(), "required": check == rankingRequired,
			"criticality": "non-critical", "prerequisites": []string{}, "scenario": scenario, "seed": "ranking-fixture", "environment": rankingEnv})
	}
	writeJSON(t, filepath.Join(root, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{receipts}})
	var rows []map[string]any
	for number := 1; number <= 30; number++ {
		enrolled := time.Date(2026, 1, number, 0, 0, 0, 0, time.UTC)
		pr := registration.PullRequest{Number: number, Head: fmt.Sprintf("%040x", number)}
		pop, err := registration.Pin(root, intakePerfeng, "catalog", pr)
		if err != nil {
			t.Fatal(err)
		}
		input := live.Input{PR: pr, Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d"), Scenario: &scenario}
		var observations []map[string]any
		records := []map[string]any{{"kind": "setup", "recordID": "setup", "environment": rankingEnv, "paidMilliseconds": 10}}
		for _, arm := range []string{"full-control", "declared-dependency", "shape-sampling", "recent-failure", "argus"} {
			records = append(records, map[string]any{"kind": "selector", "recordID": arm, "selector": arm, "paidMilliseconds": 0})
		}
		for _, receipt := range receipts {
			input.Identity = receipt.Identity()
			check := receipt.Registration.ID
			// The low-risk check also fails in the first holdout. Only the high-risk finding should earn budgeted credit there.
			broken := check == rankingHighRisk || (number == 25 && check == rankingLowRisk)
			report := rankingControlReport(t, input, receipt, pop.SnapshotRevision, root, broken)
			observations = append(observations, map[string]any{"report": report})
			for i, attempt := range report.Attempts {
				// Divide 100 ms across the paired attempts, including the confirmation retry for a break.
				count := len(report.Attempts)
				records = append(records, map[string]any{"kind": "attempt", "recordID": attempt.ID, "attemptID": attempt.ID,
					"producer": attempt.Producer, "paidMilliseconds": 100*(i+1)/count - 100*i/count})
			}
		}
		enrollment := map[string]any{"pullRequest": pr, "base": input.Base, "baselineSHA256": input.BaselineSHA, "candidateSHA256": input.CandidateSHA,
			"snapshot": pop, "eligible": eligible, "observations": observations, "completedAt": enrolled.Add(time.Hour),
			"lineage": map[string]any{"cohort": "natural", "enrolledAt": enrolled}}
		var archive json.RawMessage
		if err := runBenchmark(t, "archive", enrollment, &archive); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, map[string]any{"sequence": number, "pullRequest": pr, "base": input.Base, "observedAt": enrolled,
			"event": intakeReference, "mode": "historical", "eligibility": "eligible", "enrollmentReview": intakeReference,
			"buildReceipt": intakeReference, "enrollment": enrollment,
			"paidExport": map[string]any{"episode": benchmarkEpisodeID(t, archive), "workflow": fixtureCostWorkflow,
				"workerClass": fixtureWorkerClass, "source": intakeReference, "records": records}})
	}
	if err := runBenchmark(t, "intake", map[string]any{"evidenceKind": "synthetic", "streams": []any{
		intakeStream(t, intakePerfeng, intakeArgus, rows...),
	}}, &private); err != nil {
		t.Fatal(err)
	}
	var result struct{ FreezeEvidence json.RawMessage }
	decodeRankingFixture(t, private, &result)
	return private, result.FreezeEvidence
}

func rankingControlReport(t *testing.T, input live.Input, receipt registration.Receipt, snapshot, root string, broken bool) live.Report {
	t.Helper()
	report, err := live.Retained(input, receipt, snapshot, root)
	if err != nil {
		t.Fatal(err)
	}
	check := receipt.Registration.ID
	before := live.Attempt{ID: check + "-baseline", Side: "baseline", Mode: "live", ProviderSHA: input.BaselineSHA,
		RequestID: report.Request.RequestID, Producer: receipt.Registration.Runner, Consumer: receipt.Registration.ConsumerRevision,
		Assertion: receipt.Registration.AssertionRevision, Config: input.Scenario.Config, Start: input.Scenario.Start,
		Outcome: "passed", Output: "record"}
	after := before
	after.ID, after.Side, after.ProviderSHA = check+"-candidate", "candidate", input.CandidateSHA
	report.Finding, report.Reason = "passed", ""
	if broken {
		report.Finding = live.NewlyExposedFailure
		after.Outcome, after.Output = "failed", "empty"
	}
	report.Attempts = []live.Attempt{before, after}
	if broken {
		after.ID = check + "-retry"
		report.Attempts = append(report.Attempts, after)
	}
	return report
}

func rankingIdentity(check string) string { return rankingOwner + "/" + intakeArgus + "/" + check }

func rankingPolicy(episode string, cutoff time.Time) map[string]any {
	costs := map[string]int{}
	for _, check := range rankingChecks {
		costs[rankingIdentity(check)] = 100
	}
	return map[string]any{"episode": episode, "source": intakeReference, "recordedAt": cutoff, "workerClass": fixtureWorkerClass,
		"dependencyDecision": "eligible", "estimate": map[string]any{"source": intakeReference, "checkMilliseconds": costs,
			"setupMilliseconds": map[string]int{rankingEnv: 10}, "selectorMilliseconds": 0}}
}

func decodeRankingFixture(t *testing.T, raw []byte, output any) {
	t.Helper()
	if err := json.Unmarshal(raw, output); err != nil {
		t.Fatal(err)
	}
}

func calibratedRankingPolicy(t *testing.T, binary string, projection json.RawMessage, policy map[string]any, enrollment fixtureControl,
	target decisionEpisodeFixture, history map[string]decisionEpisodeFixture, controls map[string]fixtureControl) json.RawMessage {
	t.Helper()
	root := t.TempDir()
	argusTarget := "calibrated-target"
	manifest := fixtureDigest("synthetic ranking target manifest")
	_, repo, _ := strings.Cut(enrollment.Snapshot.Provider, "/")
	sourcePull := fixtureDigest(fmt.Sprintf(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":%q,"Number":%d}`, repo, enrollment.PullRequest.Number))
	repository := fixtureDigest(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests"}`)
	coordinates := fixtureDigest(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests","Adapter":"playwright","Project":null,"Environment":null}`)
	candidateIDs, added := map[string]string{}, map[string]int{}
	var candidates, tests []map[string]any
	var trainingTests []fixtureArgusTest
	for _, check := range rankingChecks {
		id := fixtureDigest(fmt.Sprintf(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests","Family":"functional-api","Adapter":"playwright","Project":null,"Environment":null,"SuiteKey":"api","TestKey":%q}`, check))
		candidateIDs[rankingIdentity(check)], added[rankingIdentity(check)] = id, 50
		decision, reasons, outcome := "SKIP_FOR_NOW", []string{}, "passed"
		if check == rankingRequired {
			decision, reasons = "RUN_REQUIRED", []string{"DIRECT_CAPABILITY_IMPACT"}
		}
		if check == rankingHighRisk {
			outcome = "failed"
		}
		candidates = append(candidates, map[string]any{"id": id, "repositoryKey": repository,
			"family": "functional-api", "environment": "ci", "decision": decision})
		tests = append(tests, map[string]any{"id": id, "environment": "ci", "resourceUnits": 1,
			"coldStartDurationMs": 50, "dependencies": []string{}})
		trainingTests = append(trainingTests, fixtureArgusTest{SuiteKey: "api", TestKey: check, Decision: decision,
			Reasons: reasons, Capabilities: []string{check}, MappingKeys: []string{}, Outcome: outcome, DurationMS: 50})
	}
	var training []map[string]any
	links := map[string]any{}
	for i, id := range target.History {
		control, ok := controls[id]
		if !ok {
			t.Fatalf("prior control %s is missing from the sealed projection", id)
		}
		name := fmt.Sprintf("training-%02d", i+1)
		episode := history[id]
		observation, digest := fixtureArgusObservationWithTests(t, control, episode.FeatureCutoff, name, trainingTests)
		writeJSON(t, filepath.Join(root, name+".json"), observation)
		training = append(training, map[string]any{"id": name, "observations": []string{name + ".json"}})
		links[name] = map[string]any{"episode": id, "archiveSHA256": episode.ArchiveSHA256, "observations": map[string]string{digest: coordinates}}
	}
	projectionPath, policyPath := filepath.Join(root, "projection.json"), filepath.Join(root, "review.json")
	requestPath, constraintsPath, trainingPath := filepath.Join(root, "request.json"), filepath.Join(root, "constraints.json"), filepath.Join(root, "training.json")
	writeJSON(t, projectionPath, projection)
	writeJSON(t, trainingPath, map[string]any{"apiVersion": "argus.dev/predictive-dataset-index/v1", "holdoutStart": target.FeatureCutoff.Add(-time.Second),
		"holdoutEnd": target.FeatureCutoff.Add(time.Hour), "episodes": training})
	writeJSON(t, requestPath, map[string]any{"apiVersion": "argus.dev/predictive-decisions-request/v1", "episodes": []map[string]any{{
		"id": argusTarget, "featureCutoffAt": target.FeatureCutoff, "sourcePullKey": sourcePull, "candidates": candidates,
	}}})
	writeJSON(t, constraintsPath, map[string]any{"apiVersion": "argus.dev/predictive-stage-constraints/v1", "episodes": []map[string]any{{
		"id": argusTarget, "reviewId": "synthetic-ranking-review", "reviewedBy": rankingOwner, "reviewedAt": target.FeatureCutoff.Add(-time.Minute),
		"featureCutoffAt": target.FeatureCutoff, "manifestSha256": manifest, "tests": tests,
		"environments": []map[string]any{{"key": "ci", "capacityUnits": 1, "setupDurationMs": 10}},
	}}})
	writeJSON(t, policyPath, map[string]any{"policy": policy, "argusEpisode": argusTarget, "sourcePullKey": sourcePull,
		"manifestSHA256": manifest, "history": links, "candidateIds": candidateIDs,
		"environmentIds": map[string]string{rankingEnv: "ci"}, "additionalCheckMilliseconds": added})
	out := filepath.Join(root, "result")
	args := []string{"decision-policy", "--projection", projectionPath, "--review", policyPath, "--request", requestPath,
		"--training-index", trainingPath, "--constraints", constraintsPath, "--predictive-decisions", binary,
		"--executable-sha256", fixtureDigest(string(readFixtureFile(t, binary))), "--out", out}
	if err := benchmark.Run(args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	var decision struct {
		Abstention struct {
			Episodes []struct{ ID, Mode, EvidenceState string }
		}
	}
	response := readFixtureFile(t, filepath.Join(out, "decision.json"))
	decodeRankingFixture(t, response, &decision)
	gates := decision.Abstention.Episodes
	if len(gates) != 1 || gates[0].ID != argusTarget || gates[0].Mode != "eligible" || gates[0].EvidenceState != "calibrated" {
		t.Fatalf("expected eligible calibrated Argus decision, got %+v", gates)
	}
	return readFixtureFile(t, filepath.Join(out, "policy.json"))
}

func assertCalibratedRankingSchedule(t *testing.T, freeze []byte, target string) {
	t.Helper()
	var frozen struct {
		Cohorts   []struct{ Caps map[string]int }
		Schedules []struct {
			Episode string
			Arms    []struct {
				Arm, Fallback string
				Order         []string
				Schedules     map[string]struct {
					Mode                    string
					RequiredIDs, OmittedIDs []string
					Selected                []struct{ ID string }
					EstimatedMS             int `json:"estimatedDurationMs"`
				}
			}
		}
	}
	decodeRankingFixture(t, freeze, &frozen)
	if len(frozen.Cohorts) != 1 || frozen.Cohorts[0].Caps["75"] != 232 {
		t.Fatalf("75%% of the fixture's 310 ms full control should yield a 232 ms cap, got %+v", frozen.Cohorts)
	}
	for _, episode := range frozen.Schedules {
		if episode.Episode != target {
			continue
		}
		for _, arm := range episode.Arms {
			if arm.Arm != "argus" {
				continue
			}
			wantOrder := []string{rankingIdentity(rankingHighRisk), rankingIdentity(rankingLowRisk), rankingIdentity(rankingRequired)}
			if arm.Fallback != "" || !slices.Equal(arm.Order, wantOrder) {
				t.Fatalf("frozen Argus order = %v, fallback %q, want %v", arm.Order, arm.Fallback, wantOrder)
			}
			schedule := arm.Schedules["75"]
			var selected []string
			for _, check := range schedule.Selected {
				selected = append(selected, check.ID)
			}
			if schedule.Mode != "portfolio" || schedule.EstimatedMS != 210 ||
				!slices.Equal(schedule.RequiredIDs, []string{rankingIdentity(rankingRequired)}) ||
				!slices.Equal(selected, []string{rankingIdentity(rankingRequired), rankingIdentity(rankingHighRisk)}) ||
				!slices.Equal(schedule.OmittedIDs, []string{rankingIdentity(rankingLowRisk)}) {
				t.Fatalf("75%% schedule must run the required and high-risk checks for 210 ms, omitting the low-risk check: %+v", schedule)
			}
			return
		}
	}
	t.Fatal("target has no frozen Argus schedule")
}

func assertCalibratedRankingScore(t *testing.T, score []byte, target string) {
	t.Helper()
	var card struct {
		Decision struct{ CompleteHoldoutGroups int }
		Episodes []struct {
			Episode string
			Labels  []struct{ RegistrationIdentity, Finding string }
			Replay  struct {
				Arms []struct {
					Arm  string
					Caps map[string]struct {
						Completed []struct {
							ID, Finding string
							WithinCap   bool
						}
						PaidMilliseconds int
					}
				}
			}
		}
	}
	decodeRankingFixture(t, score, &card)
	if card.Decision.CompleteHoldoutGroups != 6 {
		t.Fatalf("scorecard credited %d complete holdout groups, want 6", card.Decision.CompleteHoldoutGroups)
	}
	for _, episode := range card.Episodes {
		if episode.Episode != target {
			continue
		}
		var breaks []string
		for _, label := range episode.Labels {
			if label.Finding == live.NewlyExposedFailure {
				breaks = append(breaks, label.RegistrationIdentity)
			}
		}
		slices.Sort(breaks)
		if !slices.Equal(breaks, []string{rankingIdentity(rankingLowRisk), rankingIdentity(rankingHighRisk)}) {
			t.Fatalf("full controls should observe both optional breaks, got %v", breaks)
		}
		for _, arm := range episode.Replay.Arms {
			if arm.Arm != "argus" {
				continue
			}
			replay := arm.Caps["75"]
			if replay.PaidMilliseconds != 210 || len(replay.Completed) != 2 ||
				replay.Completed[0].ID != rankingIdentity(rankingRequired) || replay.Completed[0].Finding != "passed" || !replay.Completed[0].WithinCap ||
				replay.Completed[1].ID != rankingIdentity(rankingHighRisk) || replay.Completed[1].Finding != live.NewlyExposedFailure || !replay.Completed[1].WithinCap {
				t.Fatalf("75%% Argus replay must complete the required pass and only the high-risk break within budget: %+v", replay)
			}
			return
		}
	}
	t.Fatal("target has no scored Argus replay")
}
