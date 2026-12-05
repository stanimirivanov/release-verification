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

const (
	intakePerfeng  = "stanimirivanov/perfeng-control-plane"
	intakeArgus    = "stanimirivanov/argus"
	intakeMicrocks = "microcks/microcks"
	intakeRV       = "stanimirivanov/release-verification"
)

var intakeReference = "sha256:" + strings.Repeat("e", 64)

func TestBenchmarkIntakeRebuildsConsecutiveTwoPairBatch(t *testing.T) {
	perfeng := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", false)
	microcks := intakeFixture(t, intakeMicrocks, intakeRV, 1, 22, "historical", false)
	input := map[string]any{"evidenceKind": "synthetic", "streams": []any{
		intakeStream(t, intakePerfeng, intakeArgus, perfeng),
		intakeStream(t, intakeMicrocks, intakeRV, microcks),
	}}
	var first, second json.RawMessage
	if err := runBenchmark(t, "intake", input, &first); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(input["streams"].([]any))
	if err := runBenchmark(t, "intake", input, &second); err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("regeneration changed the batch or its archive identities")
	}
	var result struct {
		EvidenceKind string
		Split        json.RawMessage
		Census       json.RawMessage
		Episodes     []struct {
			ID, Pair, Mode, ArchiveSHA256 string
			Archive                       json.RawMessage
			Exclusions                    []string
		}
	}
	if err := json.Unmarshal(first, &result); err != nil {
		t.Fatal(err)
	}
	if result.EvidenceKind != "synthetic" || len(result.Episodes) != 2 {
		t.Fatalf("fixture intake identity or population was lost: %+v", result)
	}
	var archives []json.RawMessage
	for _, row := range result.Episodes {
		if row.ArchiveSHA256 == "" || !slices.Contains(row.Exclusions, "incomplete or contradictory full control") ||
			!slices.Contains(row.Exclusions, "runner costs incomplete") {
			t.Fatalf("intake lost archive identity or evidence gaps: %+v", row)
		}
		archives = append(archives, row.Archive)
	}
	var split, census json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": archives, "sealHoldout": true}, &split); err != nil {
		t.Fatal(err)
	}
	if string(result.Split) != string(split) {
		t.Fatalf("intake split differs from standalone split: %s vs %s", result.Split, split)
	}
	if err := runBenchmark(t, "census", map[string]any{"episodes": archives, "split": split}, &census); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Census, census) {
		t.Fatalf("intake census differs from standalone census: %s vs %s", result.Census, census)
	}
}

func intakeStream(t *testing.T, provider, consumer string, rows ...map[string]any) map[string]any {
	t.Helper()
	if rows == nil {
		rows = []map[string]any{}
	}
	source, ledger, err := fixtureClosedLedger(provider, consumer, rows)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"provider": provider, "consumer": consumer, "source": source, "sourceLedger": ledger, "ciPolicy": intakeReference,
		"workflow": fixtureCostWorkflow, "workerClass": fixtureWorkerClass,
		"firstSequence": 1, "throughSequence": len(rows), "revisions": rows,
	}
}

func fixtureClosedLedger(provider, consumer string, rows []map[string]any) (string, []byte, error) {
	closed := make([]map[string]any, len(rows))
	for i, row := range rows {
		closed[i] = map[string]any{}
		for _, key := range []string{"sequence", "pullRequest", "base", "observedAt", "event", "mode", "eligibility", "buildReceipt", "linkedPullRequests"} {
			if value, ok := row[key]; ok {
				closed[i][key] = value
			}
		}
		if row["eligibility"] == "excluded" {
			closed[i]["reason"] = row["reason"]
		}
		if enrollment, ok := row["enrollment"].(map[string]any); ok {
			if linked := enrollment["lineage"].(map[string]any)["linkedPullRequests"]; linked != nil {
				closed[i]["linkedPullRequests"] = linked
			}
		}
	}
	slices.SortFunc(closed, func(a, b map[string]any) int { return a["sequence"].(int) - b["sequence"].(int) })
	ledger, err := json.Marshal(map[string]any{"provider": provider, "consumer": consumer,
		"ciPolicy": intakeReference, "firstSequence": 1, "throughSequence": len(rows), "revisions": closed})
	return fmt.Sprintf("sha256:%x", sha256.Sum256(ledger)), ledger, err
}

func TestBenchmarkIntakeBindsEnrollmentToIndependentlyClosedLedger(t *testing.T) {
	for _, mutation := range []struct {
		name, reason string
		change       func(*testing.T, map[string]any)
	}{
		{"missing ledger", "source ledger bytes", func(_ *testing.T, stream map[string]any) { delete(stream, "sourceLedger") }},
		{"rewritten source bytes", "source ledger bytes", func(_ *testing.T, stream map[string]any) {
			stream["sourceLedger"] = append(stream["sourceLedger"].([]byte), '\n')
		}},
		{"shortened range", "source ledger scope", func(_ *testing.T, stream map[string]any) {
			stream["throughSequence"] = 1
			stream["revisions"] = stream["revisions"].([]map[string]any)[:1]
		}},
		{"changed policy", "source ledger scope", func(_ *testing.T, stream map[string]any) { stream["ciPolicy"] = fixtureCostSource }},
		{"replaced revision in an ordinal", "sequence 1 does not match the source ledger", func(_ *testing.T, stream map[string]any) {
			rows := stream["revisions"].([]map[string]any)
			rows[0]["pullRequest"], rows[0]["enrollment"] = rows[1]["pullRequest"], rows[1]["enrollment"]
		}},
		{"outcome-selected eligibility", "sequence 1 does not match the source ledger", func(_ *testing.T, stream map[string]any) {
			row := stream["revisions"].([]map[string]any)[0]
			row["eligibility"], row["reason"] = "excluded", "exclude after inspecting the control"
			delete(row, "enrollment")
		}},
		{"out-of-order source", "sequence 1 does not match the source ledger", func(t *testing.T, stream map[string]any) {
			var ledger map[string]any
			if err := json.Unmarshal(stream["sourceLedger"].([]byte), &ledger); err != nil {
				t.Fatal(err)
			}
			slices.Reverse(ledger["revisions"].([]any))
			bytes, err := json.Marshal(ledger)
			if err != nil {
				t.Fatal(err)
			}
			stream["sourceLedger"], stream["source"] = bytes, fmt.Sprintf("sha256:%x", sha256.Sum256(bytes))
		}},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			stream := intakeStream(t, intakePerfeng, intakeArgus,
				intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "historical", false),
				intakeFixture(t, intakePerfeng, intakeArgus, 2, 22, "historical", false))
			mutation.change(t, stream)
			input := map[string]any{"evidenceKind": "synthetic", "streams": []any{stream}}
			if err := runBenchmark(t, "intake", input, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), mutation.reason) {
				t.Fatalf("unbound ledger accepted or incorrect validation error: %v", err)
			}
		})
	}
	if err := runBenchmark(t, "intake", map[string]any{"evidenceKind": "synthetic", "streams": []any{intakeStream(t, intakePerfeng, intakeArgus)}}, new(json.RawMessage)); err != nil {
		t.Fatalf("empty observed window rejected: %v", err)
	}
}

func intakeFixture(t *testing.T, provider, consumer string, sequence, number int, mode string, runControl bool) map[string]any {
	t.Helper()
	dir := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	input := live.Input{PR: registration.PullRequest{Number: number, Head: fmt.Sprintf("%040x", number)},
		Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d")}
	scenario := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "fixture"}}
	receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
		ID: "continuation", Owner: "fixture-consumer-owner", Provider: provider, Target: "catalog",
		Consumer: consumer, ConsumerRevision: sha("a"), Assertion: "retrieves seeded record",
		AssertionRevision: sha("b"), Runner: "fixture-runner",
		Disclosure: registration.Disclosure{Audience: []string{"fixture-benchmark-owner"}, Fields: []string{"outcome"}},
	}}
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{
		"version": 2, "publications": [][]registration.Receipt{{receipt}},
	})
	pop, err := registration.Pin(dir, provider, "catalog", input.PR)
	if err != nil {
		t.Fatal(err)
	}
	enrolled := fmt.Sprintf("2026-01-%02dT00:00:00Z", number)
	source := map[string]any{
		"pullRequest": input.PR, "base": input.Base, "baselineSHA256": input.BaselineSHA, "candidateSHA256": input.CandidateSHA,
		"snapshot": pop, "lineage": map[string]any{"cohort": "natural", "enrolledAt": enrolled},
		"eligible": []map[string]any{{"registrationIdentity": receipt.Identity(), "required": true, "criticality": "critical",
			"prerequisites": []string{}, "scenario": scenario, "seed": "fixture", "environment": "fixture-env"}},
		"observations": []any{},
	}
	row := map[string]any{
		"sequence": sequence, "pullRequest": input.PR, "base": input.Base, "observedAt": enrolled,
		"event": intakeReference, "mode": mode, "eligibility": "eligible", "enrollmentReview": intakeReference,
		"buildReceipt": intakeReference, "enrollment": source,
	}
	if !runControl {
		return row
	}
	routes := filepath.Join(dir, "routes.json")
	writeJSON(t, routes, []map[string]any{{
		"owner": "fixture-consumer-owner", "consumer": consumer, "runner": "fixture-runner",
		"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", "continuation"},
	}})
	request := input
	request.Identity, request.Scenario = receipt.Identity(), &scenario
	report, err := live.Collect(request, receipt, pop.SnapshotRevision, routes, dir)
	if err != nil {
		t.Fatal(err)
	}
	source["observations"] = []any{map[string]any{"report": report}}
	source["completedAt"] = fmt.Sprintf("2026-01-%02dT12:00:00Z", number)

	var archived json.RawMessage
	if err := runBenchmark(t, "archive", source, &archived); err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for _, attempt := range report.Attempts {
		records = append(records, map[string]any{"kind": "attempt", "recordID": attempt.ID,
			"attemptID": attempt.ID, "producer": attempt.Producer, "paidMilliseconds": 87234 + number})
	}
	records = append(records, map[string]any{"kind": "setup", "recordID": "setup", "environment": "fixture-env", "paidMilliseconds": 28887 + number})
	for _, selector := range []string{"declared-dependency", "shape-sampling", "recent-failure", "argus", "full-control"} {
		records = append(records, map[string]any{"kind": "selector", "recordID": selector, "selector": selector, "paidMilliseconds": 0})
	}
	row["paidExport"] = map[string]any{"episode": benchmarkEpisodeID(t, archived), "workflow": fixtureCostWorkflow,
		"workerClass": fixtureWorkerClass, "source": intakeReference, "records": records}
	return row
}

func TestBenchmarkIntakeExcludesIncompletePaidOverhead(t *testing.T) {
	row := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true)
	export := row["paidExport"].(map[string]any)
	records := export["records"].([]map[string]any)
	export["records"] = slices.DeleteFunc(slices.Clone(records), func(record map[string]any) bool {
		return record["selector"] == "full-control" || record["selector"] == "argus"
	})
	input := map[string]any{"evidenceKind": "synthetic", "streams": []any{intakeStream(t, intakePerfeng, intakeArgus, row)}}
	var result struct {
		Episodes []struct {
			ID                   string
			Archive              json.RawMessage
			PaidCosts            json.RawMessage
			CostGaps, Exclusions []string
		}
		Split struct {
			Groups []struct{ Split string }
		}
		Census struct{ CompleteHoldoutGroups, ConfirmedHoldoutGroups int }
	}
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Episodes) != 1 || result.Census.CompleteHoldoutGroups != 0 || result.Census.ConfirmedHoldoutGroups != 0 ||
		len(result.Split.Groups) != 1 || result.Split.Groups[0].Split != "excluded" {
		t.Fatalf("cost gaps contributed to qualified holdout: %+v", result)
	}
	episode := result.Episodes[0]
	if episode.ID == "" || len(episode.PaidCosts) == 0 || !slices.Equal(episode.CostGaps, []string{
		`paid cost missing for selector "argus"`, `paid cost missing for selector "full-control"`,
	}) || !slices.Equal(episode.Exclusions, []string{"paid setup or full-control overhead incomplete"}) {
		t.Fatalf("retained cost evidence or distinction between gaps was lost: %+v", episode)
	}
	var archive importedArchive
	if err := json.Unmarshal(episode.Archive, &archive); err != nil {
		t.Fatal(err)
	}
	if !archive.ControlComplete || !archive.CostsComplete || archive.Checks[0].Finding != live.NewlyExposedFailure ||
		len(archive.Checks[0].RunnerCosts) != 4 {
		t.Fatalf("incomplete overhead obscured complete attempt evidence: %+v", archive)
	}

	export["records"] = slices.DeleteFunc(slices.Clone(records), func(record map[string]any) bool {
		return record["selector"] == "argus"
	})
	row["workflow"], export["workflow"] = "fixture/historical@pinned", "fixture/historical@pinned"
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	if result.Census.CompleteHoldoutGroups != 1 || result.Census.ConfirmedHoldoutGroups != 1 ||
		result.Split.Groups[0].Split != "holdout" ||
		!slices.Equal(result.Episodes[0].CostGaps, []string{`paid cost missing for selector "argus"`}) {
		t.Fatalf("a ranking selector gap changed complete live control coverage: %+v", result.Census)
	}
	export["workflow"] = "fixture/unreviewed@pinned"
	if err := runBenchmark(t, "intake", input, &result); err == nil || !strings.Contains(err.Error(), "expected workflow") {
		t.Fatalf("unreviewed paid workflow was accepted: %v", err)
	}
}

func TestBenchmarkIntakeKeepsMissingEnrollmentWithKnownLineage(t *testing.T) {
	first := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true)
	revert := intakeFixture(t, intakePerfeng, intakeArgus, 2, 22, "historical", false)
	delete(revert, "enrollment")
	revert["reason"] = "original owner approval unavailable"
	revert["linkedPullRequests"] = []any{map[string]any{"provider": intakePerfeng, "number": 21}}
	stream := intakeStream(t, intakePerfeng, intakeArgus, revert, first)
	input := map[string]any{"evidenceKind": "synthetic", "streams": []any{stream}}

	var result struct {
		Episodes []struct {
			ID         string
			Archive    json.RawMessage
			Exclusions []string
		}
		Split struct {
			Groups []struct {
				ID, Split       string
				UnarchivedCount int
			}
		}
		Census struct{ CompleteHoldoutGroups int }
	}
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Episodes) != 2 || result.Episodes[1].ID != "" || !slices.Equal(result.Episodes[1].Exclusions, []string{"original owner approval unavailable"}) {
		t.Fatalf("missing enrollment was lost: %+v", result.Episodes)
	}
	if len(result.Split.Groups) != 1 || result.Split.Groups[0].Split != "excluded" ||
		result.Split.Groups[0].ID != intakePerfeng+"#21" || result.Split.Groups[0].UnarchivedCount != 1 ||
		result.Census.CompleteHoldoutGroups != 0 {
		t.Fatalf("incomplete revert split away from its known lineage: %+v", result.Split)
	}
	revert["sequence"] = 3
	if err := runBenchmark(t, "intake", input, &result); err == nil || !strings.Contains(err.Error(), "skipped or duplicate sequence") {
		t.Fatalf("skipped source sequence was accepted: %v", err)
	}
}

func TestBenchmarkIntakeKeepsLinksThroughPolicyExcludedRevision(t *testing.T) {
	first := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true)
	second := intakeFixture(t, intakePerfeng, intakeArgus, 2, 22, "prospective", true)
	bridge := intakeFixture(t, intakePerfeng, intakeArgus, 3, 23, "prospective", false)
	delete(bridge, "enrollment")
	bridge["eligibility"], bridge["reason"] = "excluded", "CI policy excludes this revision"
	bridge["linkedPullRequests"] = []any{
		map[string]any{"provider": intakePerfeng, "number": 21},
		map[string]any{"provider": intakePerfeng, "number": 22},
	}
	var result struct {
		Episodes []struct{ Archive json.RawMessage }
		Split    struct {
			Unarchived json.RawMessage
			Groups     []struct {
				ID, Split       string
				UnarchivedCount int
				Episodes        []json.RawMessage
			}
		}
		Census struct{ CompleteHoldoutGroups int }
	}
	if err := runBenchmark(t, "intake", map[string]any{"evidenceKind": "synthetic", "streams": []any{
		intakeStream(t, intakePerfeng, intakeArgus, first, second, bridge),
	}}, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Split.Groups) != 1 || result.Census.CompleteHoldoutGroups != 1 {
		t.Fatalf("policy-excluded bridge split the archived revisions: %+v", result.Split.Groups)
	}
	group := result.Split.Groups[0]
	if group.ID != intakePerfeng+"#21" || group.Split != "holdout" || len(group.Episodes) != 2 || group.UnarchivedCount != 0 {
		t.Fatalf("bridge contributed to the eligible count: %+v", group)
	}
	var standalone map[string]any
	if err := runBenchmark(t, "split", map[string]any{"episodes": []json.RawMessage{result.Episodes[0].Archive, result.Episodes[1].Archive},
		"unarchived": result.Split.Unarchived, "sealHoldout": true}, &standalone); err != nil {
		t.Fatal(err)
	}
	if groups := standalone["groups"].([]any); len(groups) != 1 || groups[0].(map[string]any)["split"] != "holdout" {
		t.Fatalf("standalone split lost the excluded lineage bridge: %+v", standalone)
	}
}

func TestBenchmarkIntakeKeepsOriginalEnrollmentForSameBuildPair(t *testing.T) {
	first := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true)
	second := intakeFixture(t, intakePerfeng, intakeArgus, 2, 21, "prospective", false)
	newEnrollment := second["enrollment"].(map[string]any)
	originalSnapshot := newEnrollment["snapshot"].(registration.Population)
	receipt := originalSnapshot.Obligations[0].Receipt
	receipt.Revision = strings.Repeat("f", 64)
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{{receipt}}})
	snapshot, err := registration.Pin(dir, intakePerfeng, originalSnapshot.Target, originalSnapshot.PR)
	if err != nil {
		t.Fatal(err)
	}
	newEnrollment["snapshot"] = snapshot
	newEnrollment["eligible"].([]map[string]any)[0]["registrationIdentity"] = receipt.Identity()
	var result struct {
		Episodes []struct{ Archive importedArchive }
	}
	input := map[string]any{"evidenceKind": "synthetic", "streams": []any{intakeStream(t, intakePerfeng, intakeArgus, first, second)}}
	if err := runBenchmark(t, "intake", input, &result); err == nil || !strings.Contains(err.Error(), "duplicate enrollment for PR/build tuple") {
		t.Fatalf("same builds were re-enrolled against a different snapshot: %v", err)
	}

	newEnrollment["candidateSHA256"] = strings.Repeat("1", 64)
	second["buildReceipt"] = "sha256:" + strings.Repeat("1", 64)
	input["streams"] = []any{intakeStream(t, intakePerfeng, intakeArgus, first, second)}
	if err := runBenchmark(t, "intake", input, &result); err != nil || len(result.Episodes) != 2 {
		t.Fatalf("rebuilt candidate was rejected: %v, %+v", err, result)
	}
	if report := result.Episodes[0].Archive.Checks[0].Report; report == nil || len(report.Attempts) != 4 {
		t.Fatalf("original enrollment lost its repeated paired attempts: %+v", report)
	}
}

func TestBenchmarkIntakeSeparatesScorecardTelemetryCoverage(t *testing.T) {
	perfeng := []map[string]any{
		intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true),
		intakeFixture(t, intakePerfeng, intakeArgus, 2, 23, "prospective", true),
		intakeFixture(t, intakePerfeng, intakeArgus, 3, 25, "prospective", true),
		intakeFixture(t, intakePerfeng, intakeArgus, 4, 26, "prospective", true),
	}
	microcks := []map[string]any{
		intakeFixture(t, intakeMicrocks, intakeRV, 1, 22, "prospective", true),
		intakeFixture(t, intakeMicrocks, intakeRV, 2, 24, "prospective", true),
		intakeFixture(t, intakeMicrocks, intakeRV, 3, 27, "prospective", true),
	}
	perfeng[2]["enrollment"].(map[string]any)["lineage"].(map[string]any)["linkedPullRequests"] = []any{
		map[string]any{"provider": intakeMicrocks, "number": 27},
	}
	removeSelector := func(row map[string]any, selector string) {
		export := row["paidExport"].(map[string]any)
		export["records"] = slices.DeleteFunc(export["records"].([]map[string]any), func(record map[string]any) bool {
			return record["selector"] == selector
		})
	}
	removeSelector(perfeng[2], "argus")
	removeSelector(microcks[1], "shape-sampling")
	perfeng[3]["workerClass"] = "fixture-alternate"
	perfeng[3]["paidExport"].(map[string]any)["workerClass"] = "fixture-alternate"
	perfengPair, microcksPair := intakePerfeng+" → "+intakeArgus, intakeMicrocks+" → "+intakeRV
	reviews := []map[string]string{{"pair": perfengPair, "source": intakeReference}, {"pair": microcksPair, "source": fixtureCostSource}}
	input := map[string]any{"evidenceKind": "synthetic", "independentPairs": reviews, "streams": []any{
		intakeStream(t, intakePerfeng, intakeArgus, perfeng...), intakeStream(t, intakeMicrocks, intakeRV, microcks...),
	}}
	type coverage struct {
		CompleteHoldoutGroups, ConfirmedHoldoutGroups, ReviewedPairGap int
		IndependentPairs                                               []map[string]string
	}
	var result struct {
		Census            coverage
		ScorecardCoverage struct {
			coverage
			CalibrationCostGaps, HoldoutCostGaps []struct {
				Episode, Group string
				CostGaps       []string
			}
			LateCalibration, ScheduledWorkerClasses, Blockers []string
		}
		FreezeEvidence json.RawMessage
	}
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	if c := result.Census; c.CompleteHoldoutGroups != 2 || c.ConfirmedHoldoutGroups != 2 || len(c.IndependentPairs) != 2 {
		t.Fatalf("selector gaps changed the full-control census: %+v", c)
	}
	got := result.ScorecardCoverage
	if got.CompleteHoldoutGroups != 1 || got.ConfirmedHoldoutGroups != 1 || got.ReviewedPairGap != 1 ||
		!reflect.DeepEqual(got.IndependentPairs, reviews[:1]) {
		t.Fatalf("incomplete linked group contributed to scorecard coverage: %+v", got)
	}
	if len(got.CalibrationCostGaps) != 1 || got.CalibrationCostGaps[0].Group != intakeMicrocks+"#24" ||
		!slices.Equal(got.CalibrationCostGaps[0].CostGaps, []string{`paid cost missing for selector "shape-sampling"`}) ||
		len(got.HoldoutCostGaps) != 1 || !slices.Equal(got.HoldoutCostGaps[0].CostGaps, []string{`paid cost missing for selector "argus"`}) {
		t.Fatalf("private coverage lost ranking telemetry gaps: %+v", got)
	}
	if !slices.Equal(got.ScheduledWorkerClasses, []string{"fixture-alternate", fixtureWorkerClass}) ||
		!slices.Contains(got.Blockers, "mixed worker classes across scheduled episodes") ||
		!slices.Contains(got.Blockers, "missing calibration ranking telemetry") {
		t.Fatalf("private coverage lost freeze blockers: %+v", got)
	}
	if strings.Contains(string(result.FreezeEvidence), "scorecardCoverage") || strings.Contains(string(result.FreezeEvidence), "holdoutCostGaps") {
		t.Fatal("holdout scorecard coverage leaked into freeze evidence")
	}
	// This matches the earlier enrollment in the linked holdout group, even
	// though the group's final enrollment comes after the other holdout group.
	microcks[1]["enrollment"].(map[string]any)["completedAt"] = "2026-01-25T00:00:00Z"
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	got = result.ScorecardCoverage
	if len(got.CalibrationCostGaps) != 1 || !slices.Equal(got.LateCalibration, []string{got.CalibrationCostGaps[0].Episode}) ||
		!slices.Contains(got.Blockers, "calibration completed at or after the earliest holdout enrollment") {
		t.Fatalf("late calibration escaped the cutoff for the first linked holdout enrollment: %+v", got)
	}
}

func syntheticFreezeIntake(t *testing.T) (map[string]any, []map[string]string) {
	t.Helper()
	var perfeng, microcks []map[string]any
	for i := 1; i <= 3; i++ {
		perfeng = append(perfeng, intakeFixture(t, intakePerfeng, intakeArgus, i, 18+2*i, "historical", true))
		microcks = append(microcks, intakeFixture(t, intakeMicrocks, intakeRV, i, 19+2*i, "prospective", true))
	}
	// Archive pins preserve the original JSON number tokens for historical and held-out controls.
	numbers := []any{json.Number("9007199254740993"), json.Number("1e1"), json.Number("1E+02")}
	setFixtureBaselineOutput(perfeng[0], numbers)
	setFixtureBaselineOutput(microcks[len(microcks)-1], numbers)
	perfeng[0]["enrollment"].(map[string]any)["completedAt"] = "2026-01-24T00:00:00Z"
	pair := intakePerfeng + " → " + intakeArgus
	reviews := []map[string]string{{"pair": pair, "source": intakeReference}}
	input := map[string]any{"evidenceKind": "synthetic", "independentPairs": reviews, "streams": []any{
		intakeStream(t, intakePerfeng, intakeArgus, perfeng...), intakeStream(t, intakeMicrocks, intakeRV, microcks...),
	}}
	return input, reviews
}

func setFixtureBaselineOutput(revision map[string]any, output any) {
	enrollment := revision["enrollment"].(map[string]any)
	observation := enrollment["observations"].([]any)[0].(map[string]any)
	report := observation["report"].(live.Report)
	for i, attempt := range report.Attempts {
		if attempt.Side == "baseline" {
			report.Attempts[i].Output = output
		}
	}
	observation["report"] = report
}

func TestBenchmarkIntakeProjectsFreezeWithoutHoldoutTimingsOrLabels(t *testing.T) {
	input, reviews := syntheticFreezeIntake(t)
	var result struct {
		Episodes []struct {
			ID                 string
			Archive, PaidCosts json.RawMessage
		}
		Census struct {
			CompleteHoldoutGroups, ConfirmedHoldoutGroups, PairGap, ReviewedPairGap int
			IndependentPairs                                                        []map[string]string
		}
		FreezeEvidence struct {
			EvidenceKind               string
			Split                      json.RawMessage
			Archives, CalibrationCosts []json.RawMessage
			PolicyEnrollments          []struct {
				Episode, EnrollmentSHA256 string
				Enrollment                map[string]any
			}
		}
	}
	if err := runBenchmark(t, "intake", input, &result); err != nil {
		t.Fatal(err)
	}
	if c := result.Census; c.CompleteHoldoutGroups != 2 || c.ConfirmedHoldoutGroups != 2 || c.PairGap != 0 ||
		c.ReviewedPairGap != 1 || !reflect.DeepEqual(c.IndependentPairs, reviews) {
		t.Fatalf("observed pairs counted as independently reviewed: %+v", c)
	}
	projection := result.FreezeEvidence
	if projection.EvidenceKind != "synthetic" || len(projection.Archives) != 4 ||
		len(projection.CalibrationCosts) != 1 || len(projection.PolicyEnrollments) != 3 {
		t.Fatalf("unexpected freeze population: %+v", projection)
	}
	data, err := json.Marshal(projection)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"2026-01-24T12:00:00Z", "2026-01-25T12:00:00Z", "87258", "87259", "28911", "28912", "confirmedHoldoutGroups"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("holdout outcome or timing leaked into freeze evidence: %q", private)
		}
	}
	var manifest struct {
		Groups []struct {
			Split    string
			Episodes []struct {
				ID      string
				History []string
			}
		}
	}
	if err := json.Unmarshal(projection.Split, &manifest); err != nil {
		t.Fatal(err)
	}
	early := []string{manifest.Groups[0].Episodes[0].ID, manifest.Groups[1].Episodes[0].ID,
		manifest.Groups[2].Episodes[0].ID, manifest.Groups[3].Episodes[0].ID}
	for i, group := range manifest.Groups[4:] {
		want := early
		if i == 0 {
			want = early[1:]
		}
		if group.Split != "holdout" || !slices.Equal(group.Episodes[0].History, want) {
			t.Fatalf("holdout history is outside the cutoff: %+v", group)
		}
	}
	var policies []map[string]any
	for _, policy := range projection.PolicyEnrollments {
		enrollment := policy.Enrollment
		if policy.EnrollmentSHA256 == "" || enrollment["completedAt"] != nil || enrollment["observations"] != nil {
			t.Fatalf("policy enrollment included control evidence: %+v", policy)
		}
		review := fixtureReviewedPolicy(policy.Episode, enrollment)
		review["enrollment"] = enrollment
		policies = append(policies, review)
	}
	freezeInput := map[string]any{"split": projection.Split, "archives": projection.Archives,
		"calibrationCosts": projection.CalibrationCosts, "policies": policies}
	binary := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	var frozen json.RawMessage
	if binary == "" {
		// Freeze validates the entire projection before initializing the producer scheduler.
		if err := runBenchmark(t, "freeze", freezeInput, &frozen); err == nil || !strings.Contains(err.Error(), "scheduler") {
			t.Fatalf("projected evidence did not reach scheduler validation: %v", err)
		}
	} else {
		bytes, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		freezeInput["scheduler"] = map[string]any{"executable": binary, "sha256": fmt.Sprintf("%x", sha256.Sum256(bytes)), "timeoutMilliseconds": 2000,
			"producerRevision": fixtureProducerRevision, "requestVersion": "argus.dev/predictive-ordered-schedule-request/v1",
			"responseVersion": "argus.dev/predictive-ordered-schedule/v1"}
		if err := runBenchmark(t, "freeze", freezeInput, &frozen); err != nil {
			t.Fatal(err)
		}
		holdout := map[string]bool{manifest.Groups[4].Episodes[0].ID: true, manifest.Groups[5].Episodes[0].ID: true}
		var archives, costs []json.RawMessage
		for _, row := range result.Episodes {
			if holdout[row.ID] {
				archives, costs = append(archives, row.Archive), append(costs, row.PaidCosts)
			}
		}
		var scorecard struct {
			Decision struct {
				CompleteGroups int `json:"completeHoldoutGroups"`
			}
		}
		if err := runBenchmark(t, "scorecard", map[string]any{
			"freeze": frozen, "freezeSHA256": fmt.Sprintf("%x", sha256.Sum256(frozen)), "split": projection.Split,
			"archives": archives, "costs": costs, "independentPairs": reviews,
		}, &scorecard); err != nil || scorecard.Decision.CompleteGroups != 2 {
			t.Fatalf("sealed split did not reconcile after freeze: %v, %+v", err, scorecard)
		}
	}
	for _, row := range result.Episodes {
		if row.ID != manifest.Groups[4].Episodes[0].ID {
			continue
		}
		freezeInput["archives"] = append(slices.Clone(projection.Archives), row.Archive)
		if err := runBenchmark(t, "freeze", freezeInput, &frozen); err == nil || !strings.Contains(err.Error(), "holdout archive") {
			t.Fatalf("freeze accepted a held-out control archive: %v", err)
		}
		freezeInput["archives"] = projection.Archives
		freezeInput["calibrationCosts"] = append(slices.Clone(projection.CalibrationCosts), row.PaidCosts)
		if err := runBenchmark(t, "freeze", freezeInput, &frozen); err == nil || !strings.Contains(err.Error(), "unexpected or duplicate calibration costs") {
			t.Fatalf("freeze accepted held-out costs: %v", err)
		}
		return
	}
	t.Fatal("expected pinned holdout archive and paid costs in the restricted result")
}

func fixtureReviewedPolicy(episode string, enrollment map[string]any) map[string]any {
	identity := enrollment["eligible"].([]any)[0].(map[string]any)["registrationIdentity"].(string)
	return map[string]any{"episode": episode,
		"source": intakeReference, "recordedAt": enrollment["lineage"].(map[string]any)["enrolledAt"],
		"workerClass": fixtureWorkerClass, "dependencyDecision": "eligible",
		"estimate": map[string]any{"source": intakeReference, "checkMilliseconds": map[string]int{identity: 100},
			"setupMilliseconds": map[string]int{"fixture-env": 10}, "selectorMilliseconds": 0}}
}
