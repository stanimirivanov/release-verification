package benchmark_test

import (
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

const fixtureCostWorkflow = "fixture/paired-control@v1"
const fixtureWorkerClass = "fixture-linux"

var fixtureCostSource = "sha256:" + strings.Repeat("f", 64)

type importedCosts struct {
	Archive json.RawMessage
	Costs   struct {
		Episode, Source, WorkerClass string
		SetupMilliseconds            map[string]*int64
		SelectorMilliseconds         map[string]*int64
	}
	Gaps []string
}

type importedArchive struct {
	ControlComplete, CostsComplete bool
	Checks                         []struct {
		Finding     string
		Report      *live.Report
		RunnerCosts []struct {
			Producer, AttemptID, Source string
			PaidMilliseconds            *int64
		}
	}
}

func TestBenchmarkImportsPaidAttemptAndOverheadEvidence(t *testing.T) {
	archive, input, _ := costImportFixture(t)
	var original importedArchive
	if err := json.Unmarshal(archive, &original); err != nil {
		t.Fatal(err)
	}
	var imported importedCosts
	if err := runBenchmark(t, "import-costs", input, &imported); err != nil {
		t.Fatal(err)
	}
	var reconciled importedArchive
	if err := json.Unmarshal(imported.Archive, &reconciled); err != nil {
		t.Fatal(err)
	}
	if len(imported.Gaps) != 0 || !reconciled.ControlComplete || !reconciled.CostsComplete {
		t.Fatalf("complete owner export left gaps: %v, archive: %+v", imported.Gaps, reconciled)
	}
	before, after := original.Checks[0], reconciled.Checks[0]
	if after.Finding != live.NewlyExposedFailure || !reflect.DeepEqual(before.Report, after.Report) {
		t.Fatalf("import altered retained M2 evidence: %+v", after)
	}
	expected := map[string]int64{"before": 101, "after": 202, "retry": 303, "interrupted": 404}
	if len(after.RunnerCosts) != len(expected) {
		t.Fatalf("runner cost coverage = %+v, want four attempts", after.RunnerCosts)
	}
	for _, cost := range after.RunnerCosts {
		want, ok := expected[cost.AttemptID]
		if !ok || cost.Producer != "fixture-argus" || cost.Source != fixtureCostSource ||
			cost.PaidMilliseconds == nil || *cost.PaidMilliseconds != want {
			t.Fatalf("attempt %q lost paid amount or provenance: %+v", cost.AttemptID, cost)
		}
	}
	costs := imported.Costs
	if costs.Episode != input["export"].(map[string]any)["episode"] ||
		costs.Source != fixtureCostSource || costs.WorkerClass != fixtureWorkerClass ||
		costs.SetupMilliseconds["fixture-env"] == nil || *costs.SetupMilliseconds["fixture-env"] != 505 ||
		costs.SelectorMilliseconds["argus"] == nil || *costs.SelectorMilliseconds["argus"] != 0 ||
		costs.SelectorMilliseconds["full-control"] == nil || *costs.SelectorMilliseconds["full-control"] != 606 {
		t.Fatalf("worker, source or overhead lost: %+v", costs)
	}
	if err := runBenchmark(t, "split", map[string]any{"episodes": []json.RawMessage{imported.Archive}}, new(json.RawMessage)); err != nil {
		t.Fatalf("import did not produce a valid benchmark archive: %v", err)
	}
}

func TestBenchmarkSplitUsesImportedFullControlOverhead(t *testing.T) {
	for _, missing := range []struct{ kind, field, value, split string }{
		{"setup", "environment", "fixture-env", "excluded"},
		{"selector", "selector", "full-control", "excluded"},
		{"selector", "selector", "argus", "holdout"},
	} {
		t.Run(missing.value, func(t *testing.T) {
			row := intakeFixture(t, intakePerfeng, intakeArgus, 1, 21, "prospective", true)
			var original json.RawMessage
			if err := runBenchmark(t, "archive", row["enrollment"], &original); err != nil {
				t.Fatal(err)
			}
			export := row["paidExport"].(map[string]any)
			export["records"] = slices.DeleteFunc(export["records"].([]map[string]any), func(record map[string]any) bool {
				return record["kind"] == missing.kind && record[missing.field] == missing.value
			})
			input := map[string]any{"archive": original, "workflow": fixtureCostWorkflow, "workerClass": fixtureWorkerClass, "export": export}
			var imported importedCosts
			if err := runBenchmark(t, "import-costs", input, &imported); err != nil {
				t.Fatal(err)
			}
			var split struct{ Groups []struct{ Split string } }
			if err := runBenchmark(t, "split", map[string]any{"episodes": []json.RawMessage{imported.Archive}}, &split); err != nil {
				t.Fatal(err)
			}
			if len(imported.Gaps) != 1 || len(split.Groups) != 1 || split.Groups[0].Split != missing.split {
				t.Fatalf("import-costs then split with missing %s: got %+v and %v, want %s", missing.value, split.Groups, imported.Gaps, missing.split)
			}
		})
	}
}

func TestBenchmarkImportsSharedOwnerReceiptForMeasuredZero(t *testing.T) {
	_, input, records := costImportFixture(t)
	for _, record := range records {
		record["sourceRecordID"] = "owner-run/job-45"
		record["paidMilliseconds"] = 0
	}
	var imported importedCosts
	if err := runBenchmark(t, "import-costs", input, &imported); err != nil {
		t.Fatal(err)
	}
	if len(imported.Gaps) != 0 ||
		imported.Costs.SetupMilliseconds["fixture-env"] == nil || *imported.Costs.SetupMilliseconds["fixture-env"] != 0 ||
		imported.Costs.SelectorMilliseconds["full-control"] == nil || *imported.Costs.SelectorMilliseconds["full-control"] != 0 {
		t.Fatalf("shared measured zero became an unknown overhead: %+v", imported)
	}
	records[0]["paidMilliseconds"] = 125
	if err := runBenchmark(t, "import-costs", input, &imported); err == nil ||
		!strings.Contains(err.Error(), `ambiguous original paid record "owner-run/job-45"`) {
		t.Fatalf("import should reject positive allocation from a shared owner receipt, got %v", err)
	}
	for _, record := range records[2:] {
		delete(record, "sourceRecordID")
	}
	for _, amounts := range [][2]any{{125, nil}, {nil, 125}} {
		records[0]["paidMilliseconds"], records[1]["paidMilliseconds"] = amounts[0], amounts[1]
		if err := runBenchmark(t, "import-costs", input, new(importedCosts)); err == nil ||
			!strings.Contains(err.Error(), `ambiguous original paid record "owner-run/job-45"`) {
			t.Fatalf("shared positive and unknown amounts %v should be rejected, got %v", amounts, err)
		}
	}
}

func TestBenchmarkCostImportKeepsSharedAggregateAndMissingChargesIncomplete(t *testing.T) {
	archive, input, records := costImportFixture(t)
	export := input["export"].(map[string]any)
	export["records"] = records[1:]
	for _, record := range []map[string]any{records[2], records[4], records[6]} {
		record["sourceRecordID"] = "owner-run/aggregate-without-allocation"
	}
	records[2]["paidMilliseconds"] = nil
	delete(records[4], "paidMilliseconds")

	var first json.RawMessage
	if err := runBenchmark(t, "import-costs", input, &first); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(records[1:])
	var reordered json.RawMessage
	if err := runBenchmark(t, "import-costs", input, &reordered); err != nil {
		t.Fatal(err)
	}
	if string(first) != string(reordered) {
		t.Fatal("reordering the export changed the reconciliation")
	}

	var imported importedCosts
	if err := json.Unmarshal(first, &imported); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`paid cost unknown for setup "fixture-env" in record "owner-job-5"`,
		`paid cost missing for attempt "fixture-argus"/"before"`,
		`paid cost unknown for attempt "fixture-argus"/"retry" in record "owner-job-3"`,
	}
	if !slices.Equal(imported.Gaps, want) || imported.Costs.SetupMilliseconds["fixture-env"] != nil {
		t.Fatalf("missing and unknown costs were not retained as gaps: %+v", imported)
	}
	if zero := imported.Costs.SelectorMilliseconds["argus"]; zero == nil || *zero != 0 {
		t.Fatalf("explicit zero cost was lost on a shared receipt: %+v", imported.Costs.SelectorMilliseconds)
	}
	var original, reconciled importedArchive
	if err := json.Unmarshal(archive, &original); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(imported.Archive, &reconciled); err != nil {
		t.Fatal(err)
	}
	if reconciled.CostsComplete || !reconciled.ControlComplete || reconciled.Checks[0].Finding != live.NewlyExposedFailure ||
		!reflect.DeepEqual(original.Checks[0].Report, reconciled.Checks[0].Report) {
		t.Fatalf("telemetry gap changed retained M2 evidence: %+v", reconciled)
	}
	charges := map[string]int64{}
	for _, cost := range reconciled.Checks[0].RunnerCosts {
		if cost.PaidMilliseconds == nil {
			t.Fatalf("recorded unknown attempt charge: %+v", cost)
		}
		charges[cost.AttemptID] = *cost.PaidMilliseconds
	}
	if !maps.Equal(charges, map[string]int64{"after": 202, "interrupted": 404}) {
		t.Fatalf("joined attempt charges = %v, want the two independently attributed charges", charges)
	}
}

func TestBenchmarkCostImportRejectsInvalidAttribution(t *testing.T) {
	for _, test := range []struct {
		name, field, want string
		row               int
		value             any
	}{
		{name: "duplicate source line", row: 1, field: "recordID", value: "owner-job-1", want: "duplicate paid record ID"},
		{name: "multiple lines for one attempt", row: 1, field: "attemptID", value: "before", want: "ambiguous paid cost for attempt"},
		{name: "unknown producer", row: 1, field: "producer", value: "foreign", want: "unmatched paid record"},
		{name: "unknown attempt", row: 1, field: "attemptID", value: "foreign", want: "unmatched paid record"},
		{name: "unknown environment", row: 4, field: "environment", value: "foreign", want: "unmatched paid record"},
		{name: "unknown selector", row: 5, field: "selector", value: "foreign", want: "unmatched paid record"},
		{name: "mixed component", row: 5, field: "environment", value: "fixture-env", want: "unmatched paid record"},
		{name: "negative amount", row: 0, field: "paidMilliseconds", value: -1, want: "negative paid milliseconds"},
		{name: "overflow", row: 0, field: "paidMilliseconds", value: int64(math.MaxInt64), want: "paid paired cost exceeds supported range"},
		{name: "foreign episode", row: -1, field: "episode", value: "foreign", want: "must match the archive episode"},
		{name: "foreign workflow", row: -1, field: "workflow", value: "foreign", want: "expected workflow"},
		{name: "foreign worker", row: -1, field: "workerClass", value: "foreign", want: "expected workflow and worker class"},
		{name: "mutable source", row: -1, field: "source", value: "runner/latest", want: "sha256 digest"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, input, records := costImportFixture(t)
			if test.row < 0 {
				input["export"].(map[string]any)[test.field] = test.value
			} else {
				records[test.row][test.field] = test.value
			}
			if err := runBenchmark(t, "import-costs", input, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid record should fail with %q, got %v", test.want, err)
			}
		})
	}
}

func TestBenchmarkCostImportRefusesToOverwritePriorCharges(t *testing.T) {
	_, input, _ := costImportFixture(t)
	var imported importedCosts
	if err := runBenchmark(t, "import-costs", input, &imported); err != nil {
		t.Fatal(err)
	}
	again := maps.Clone(input)
	again["archive"] = imported.Archive
	if err := runBenchmark(t, "import-costs", again, new(importedCosts)); err == nil || !strings.Contains(err.Error(), "archive without runner costs") {
		t.Fatalf("archive with prior paid charges should fail explicitly, got %v", err)
	}
}

func costImportFixture(t *testing.T) (json.RawMessage, map[string]any, []map[string]any) {
	t.Helper()
	dir := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	input := live.Input{PR: registration.PullRequest{Number: 380, Head: sha("a")},
		Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d")}
	scenario := live.Scenario{Config: map[string]string{"scenario": "single-page=false"},
		Start: map[string]string{"seed": "catalog-fixture", "reset": "fresh provider"}}
	receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
		ID: "continuation", Owner: "argus-pilot", Provider: "fixture/perfeng", Target: "catalog",
		Consumer: "fixture/argus", ConsumerRevision: sha("a"), Assertion: "retrieves seeded record",
		AssertionRevision: sha("b"), Runner: "fixture-argus",
		Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
	}}
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{
		"version": 2, "publications": [][]registration.Receipt{{receipt}},
	})
	routes := filepath.Join(dir, "routes.json")
	writeJSON(t, routes, []map[string]any{{
		"owner": "argus-pilot", "consumer": "fixture/argus", "runner": "fixture-argus",
		"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", "continuation"},
	}})
	pop, err := registration.Pin(dir, "fixture/perfeng", "catalog", input.PR)
	if err != nil {
		t.Fatal(err)
	}
	request := input
	request.Identity, request.Scenario = receipt.Identity(), &scenario
	report, err := live.Collect(request, receipt, pop.SnapshotRevision, routes, dir)
	if err != nil {
		t.Fatal(err)
	}
	enrollment := map[string]any{
		"pullRequest": input.PR, "base": input.Base, "baselineSHA256": input.BaselineSHA, "candidateSHA256": input.CandidateSHA,
		"snapshot": pop, "lineage": map[string]string{"cohort": "pilot", "enrolledAt": "2026-01-02T00:00:00Z"},
		"completedAt": "2026-01-02T12:00:00Z", "observations": []map[string]any{{"report": report}},
		"eligible": []map[string]any{{"registrationIdentity": receipt.Identity(), "required": true,
			"prerequisites": []string{}, "scenario": scenario, "seed": "catalog-fixture", "environment": "fixture-env"}},
	}
	var archive json.RawMessage
	if err := runBenchmark(t, "archive", enrollment, &archive); err != nil {
		t.Fatal(err)
	}
	records := []map[string]any{
		{"recordID": "owner-job-1", "kind": "attempt", "producer": "fixture-argus", "attemptID": "before", "paidMilliseconds": 101},
		{"recordID": "owner-job-2", "kind": "attempt", "producer": "fixture-argus", "attemptID": "after", "paidMilliseconds": 202},
		{"recordID": "owner-job-3", "kind": "attempt", "producer": "fixture-argus", "attemptID": "retry", "paidMilliseconds": 303},
		{"recordID": "owner-job-4", "kind": "attempt", "producer": "fixture-argus", "attemptID": "interrupted", "paidMilliseconds": 404},
		{"recordID": "owner-job-5", "kind": "setup", "environment": "fixture-env", "paidMilliseconds": 505},
		{"recordID": "owner-job-6", "kind": "selector", "selector": "full-control", "paidMilliseconds": 606},
		{"recordID": "owner-job-7", "kind": "selector", "selector": "argus", "paidMilliseconds": 0},
		{"recordID": "owner-job-8", "kind": "selector", "selector": "declared-dependency", "paidMilliseconds": 1},
		{"recordID": "owner-job-9", "kind": "selector", "selector": "shape-sampling", "paidMilliseconds": 2},
		{"recordID": "owner-job-10", "kind": "selector", "selector": "recent-failure", "paidMilliseconds": 3},
	}
	return archive, map[string]any{"archive": archive, "workflow": fixtureCostWorkflow, "workerClass": fixtureWorkerClass,
		"export": map[string]any{"episode": benchmarkEpisodeID(t, archive), "workflow": fixtureCostWorkflow,
			"workerClass": fixtureWorkerClass, "source": fixtureCostSource, "records": records}}, records
}
func benchmarkEpisodeID(t *testing.T, archive json.RawMessage) string {
	t.Helper()
	var split struct {
		Groups []struct{ Episodes []struct{ ID string } }
	}
	if err := runBenchmark(t, "split", map[string]any{"episodes": []json.RawMessage{archive}}, &split); err != nil {
		t.Fatal(err)
	}
	return split.Groups[0].Episodes[0].ID
}
