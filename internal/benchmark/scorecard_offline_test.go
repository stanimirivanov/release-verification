package benchmark_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkScoresSyntheticFreezeOffline(t *testing.T) {
	var first []byte
	for run := range 2 {
		input := makeOfflineScorecardFixture(t)
		args := offlineScorecardArgs(t, input)
		want := directScorecard(t, input)
		var got bytes.Buffer
		if err := benchmark.Run(args, strings.NewReader(""), &got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want) {
			t.Fatal("offline scorecard differs from the native scorecard")
		}
		if run == 0 {
			first = got.Bytes()
		} else if !bytes.Equal(first, got.Bytes()) {
			t.Fatal("repeating intake and freeze changed the offline scorecard")
		}
	}
	var result struct {
		Decision struct {
			CompleteHoldoutGroups     int
			QualifiedIndependentPairs []string
		}
	}
	if err := json.Unmarshal(first, &result); err != nil {
		t.Fatal(err)
	}
	if result.Decision.CompleteHoldoutGroups != 2 || len(result.Decision.QualifiedIndependentPairs) != 2 {
		t.Fatalf("wanted complete coverage of two synthetic holdout pairs, got %+v", result.Decision)
	}
}

func TestBenchmarkRejectsMismatchedOfflineScorecardEvidence(t *testing.T) {
	input := makeOfflineScorecardFixture(t)
	for _, test := range []struct {
		name, diagnostic string
		modify           func(map[string]any)
	}{
		{"freeze", "benchmark freeze does not match pinned SHA-256", func(in map[string]any) {
			frozen := in["freeze"].(json.RawMessage)
			in["freeze"] = json.RawMessage(bytes.Replace(frozen, []byte(`"version":1`), []byte(`"version":2`), 1))
		}},
		{"retained digest", "benchmark freeze does not match pinned SHA-256", func(in map[string]any) {
			in["freezeSHA256"] = strings.Repeat("a", 64)
		}},
		{"unsealed split", "expected the original sealed holdout split", func(in map[string]any) {
			split := in["split"].(json.RawMessage)
			in["split"] = json.RawMessage(bytes.Replace(split, []byte(`"holdoutSealed":true`), []byte(`"holdoutSealed":false`), 1))
		}},
		{"mismatched split", "scorecard split does not match the pinned split", func(in map[string]any) {
			split := in["split"].(json.RawMessage)
			in["split"] = json.RawMessage(bytes.Replace(split, []byte(`"version":1`), []byte(`"version":2`), 1))
		}},
		{"archive", "unexpected or duplicate pinned holdout archive", func(in map[string]any) {
			archives := slices.Clone(in["archives"].([]json.RawMessage))
			old := []byte(`"candidateSHA256":"` + strings.Repeat("d", 64) + `"`)
			changed := []byte(`"candidateSHA256":"` + strings.Repeat("f", 64) + `"`)
			archives[0] = bytes.Replace(archives[0], old, changed, 1)
			in["archives"] = archives
		}},
		{"paid costs", "unexpected or duplicate holdout cost evidence", func(in map[string]any) {
			costs := slices.Clone(in["costs"].([]json.RawMessage))
			costs[0] = bytes.Replace(costs[0], []byte(`"episode":"`), []byte(`"episode":"unrelated/`), 1)
			in["costs"] = costs
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := maps.Clone(input)
			test.modify(changed)
			var got bytes.Buffer
			err := benchmark.Run(offlineScorecardArgs(t, changed), strings.NewReader(""), &got)
			if err == nil || !strings.Contains(err.Error(), test.diagnostic) || got.Len() != 0 {
				t.Fatalf("want %q and no scorecard, got %v and %d output bytes", test.diagnostic, err, got.Len())
			}
		})
	}
}

func TestBenchmarkReportsIncompleteOfflineScorecardEvidence(t *testing.T) {
	input := makeOfflineScorecardFixture(t)
	input["archives"] = input["archives"].([]json.RawMessage)[1:]
	input["costs"] = input["costs"].([]json.RawMessage)[:0]
	var got bytes.Buffer
	if err := benchmark.Run(offlineScorecardArgs(t, input), strings.NewReader(""), &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), directScorecard(t, input)) {
		t.Fatal("offline scorecard changed the native treatment of missing evidence")
	}
	var result struct {
		Episodes []struct{ EvidenceGaps []string }
		Decision struct {
			Recommendation        string
			CompleteHoldoutGroups int
			Reasons               []string
		}
	}
	if err := json.Unmarshal(got.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Decision.CompleteHoldoutGroups != 0 || result.Decision.Recommendation != "retain deterministic selection" ||
		!slices.Contains(result.Decision.Reasons, "missing held-out evidence") {
		t.Fatalf("incomplete holdout evidence did not block advancement: %+v", result.Decision)
	}
	if !slices.ContainsFunc(result.Episodes, func(episode struct{ EvidenceGaps []string }) bool {
		return slices.Contains(episode.EvidenceGaps, "holdout archive missing") &&
			slices.Contains(episode.EvidenceGaps, "paid holdout cost evidence missing")
	}) {
		t.Fatalf("missing archive and paid costs were not reported: %+v", result.Episodes)
	}
}

func makeOfflineScorecardFixture(t *testing.T) map[string]any {
	t.Helper()
	input, _ := makeRetainedOfflineScorecardFixture(t)
	return input
}

func makeRetainedOfflineScorecardFixture(t *testing.T) (map[string]any, json.RawMessage) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the freeze-intake handoff fixture requires Linux")
	}
	input, reviews := syntheticFreezeIntake(t)
	reviews = append(reviews, map[string]string{"pair": intakeMicrocks + " → " + intakeRV, "source": intakeReference})
	input["independentPairs"] = reviews

	var batch struct {
		FreezeEvidence json.RawMessage
		Episodes       []struct {
			ID                 string
			Archive, PaidCosts json.RawMessage
		}
	}
	var retained json.RawMessage
	if err := runBenchmark(t, "intake", input, &retained); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(retained, &batch); err != nil {
		t.Fatal(err)
	}
	var projection struct {
		Split             json.RawMessage
		PolicyEnrollments []struct {
			Episode    string
			Enrollment map[string]any
		}
	}
	if err := json.Unmarshal(batch.FreezeEvidence, &projection); err != nil {
		t.Fatal(err)
	}
	var split struct {
		Groups []struct {
			Split    string
			Episodes []struct{ ID string }
		}
	}
	if err := json.Unmarshal(projection.Split, &split); err != nil {
		t.Fatal(err)
	}
	holdout := map[string]bool{}
	for _, group := range split.Groups {
		if group.Split == "holdout" {
			for _, row := range group.Episodes {
				holdout[row.ID] = true
			}
		}
	}
	var archives, costs []json.RawMessage
	for _, row := range batch.Episodes {
		if holdout[row.ID] {
			archives = append(archives, row.Archive)
			costs = append(costs, row.PaidCosts)
		}
	}

	var policies []map[string]any
	for _, row := range projection.PolicyEnrollments {
		policies = append(policies, fixtureReviewedPolicy(row.Episode, row.Enrollment))
	}
	executable, pinned := os.LookupEnv("RV_ARGUS_ORDERED_SCHEDULE")
	revision := reviewedSchedulerRevision
	if !pinned {
		revision = fixtureProducerRevision
		executable = filepath.Join(t.TempDir(), "scheduler")
		script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestOfflineScorecardSchedulerFixture$ -- scheduler\n", os.Args[0])
		if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := map[string]any{"executable": executable, "sha256": fixtureDigest(string(binary)),
		"producerRevision": revision, "timeoutMilliseconds": 2000,
		"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1"}
	args, out := freezeIntakeArgs(t, batch.FreezeEvidence, policies, scheduler)
	if err := benchmark.Run(args, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	frozen, err := os.ReadFile(filepath.Join(out, "freeze.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := os.ReadFile(filepath.Join(out, "freeze.sha256"))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"freeze": json.RawMessage(frozen), "freezeSHA256": strings.TrimSpace(string(digest)),
		"split": projection.Split, "archives": archives, "costs": costs, "independentPairs": reviews}, retained
}

func offlineScorecardArgs(t *testing.T, input map[string]any) []string {
	t.Helper()
	dir := t.TempDir()
	digest := filepath.Join(dir, "freeze.sha256")
	if err := os.WriteFile(digest, []byte(input["freezeSHA256"].(string)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	frozen := filepath.Join(dir, "freeze.json")
	if err := os.WriteFile(frozen, input["freeze"].(json.RawMessage), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"scorecard-offline", "--freeze", frozen, "--freeze-sha256", digest}
	for _, file := range []struct{ flag, key string }{
		{"split", "split"}, {"archives", "archives"}, {"costs", "costs"}, {"independent-pairs", "independentPairs"},
	} {
		path := filepath.Join(dir, file.flag+".json")
		writeJSON(t, path, input[file.key])
		args = append(args, "--"+file.flag, path)
	}
	return args
}

func directScorecard(t *testing.T, input map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var result bytes.Buffer
	if err := benchmark.Run([]string{"scorecard"}, bytes.NewReader(data), &result); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func TestOfflineScorecardSchedulerFixture(t *testing.T) {
	if os.Args[len(os.Args)-1] != "scheduler" {
		return
	}
	var request struct {
		APIVersion       string
		BudgetMS         int64
		OverheadMS       int64
		ForceFullControl bool
		Order            []string
		Checks           []struct {
			ID          string
			Environment string
			DurationMS  int64
			Required    bool
		}
		Environments []struct {
			ID      string
			SetupMS int64
		}
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		t.Fatal(err)
	}
	if request.APIVersion != "argus.dev/predictive-ordered-schedule-request/v1" || request.OverheadMS != 0 ||
		request.ForceFullControl || len(request.Order) != 1 || len(request.Checks) != 1 || len(request.Environments) != 1 {
		t.Fatalf("unexpected scheduler fixture request: %+v", request)
	}
	check, env := request.Checks[0], request.Environments[0]
	if check.ID != request.Order[0] || !check.Required || check.Environment != env.ID ||
		check.DurationMS != 100 || env.SetupMS != 10 || request.BudgetMS < 110 {
		t.Fatalf("unexpected one-check scheduler fixture: %+v", request)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"apiVersion": "argus.dev/predictive-ordered-schedule/v1", "mode": "portfolio",
		"order": request.Order, "requiredIds": request.Order, "omittedIds": []string{},
		"selected":            []map[string]any{{"id": check.ID, "reason": "required", "startMs": 10, "endMs": 110}},
		"estimatedDurationMs": 110, "overBudget": false,
	}); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}
