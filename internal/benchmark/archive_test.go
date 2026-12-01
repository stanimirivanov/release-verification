package benchmark_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func runBenchmark(t *testing.T, command string, input any, output any) error {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := benchmark.Run([]string{command}, bytes.NewReader(data), &out); err != nil {
		return err
	}
	return json.Unmarshal(out.Bytes(), output)
}

func TestArchiveReconcilesWholeLivePopulation(t *testing.T) {
	dir := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	input := live.Input{PR: registration.PullRequest{Number: 24, Head: sha("a")},
		Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d")}
	scenario := live.Scenario{Config: map[string]string{"environment": "isolated linux runner"},
		Start: map[string]string{"seed": "catalog-v1", "reset": "fresh process"}}
	var receipts []registration.Receipt
	var routes, eligible, reports []map[string]any
	for _, id := range []string{"baseline", "break", "conflict", "interrupted", "missing"} {
		receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
			ID: id, Owner: "consumer-owner", Provider: "source/provider", Target: "integration",
			Consumer: "team/consumer", ConsumerRevision: sha("a"), Assertion: "retrieves seeded record",
			AssertionRevision: sha("b"), Runner: id,
			Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
		}}
		receipts = append(receipts, receipt)
		routes = append(routes, map[string]any{"owner": "consumer-owner", "consumer": "team/consumer", "runner": id,
			"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", id}})
		var prereqs []string
		if id == "break" {
			prereqs = []string{"consumer-owner/team/consumer/baseline"}
		}
		eligible = append(eligible, map[string]any{"registrationIdentity": receipt.Identity(),
			"required": id == "baseline", "prerequisites": prereqs, "scenario": scenario, "seed": "catalog-v1", "environment": "isolated linux runner"})
	}
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{receipts}})
	routesPath := filepath.Join(dir, "routes.json")
	writeJSON(t, routesPath, routes)
	pop, err := registration.Pin(dir, "source/provider", "integration", input.PR)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range pop.Obligations {
		if item.Registration.ID == "missing" {
			continue
		}
		request := input
		request.Identity, request.Scenario = item.Identity(), &scenario
		report, err := live.Collect(request, item.Receipt, pop.SnapshotRevision, routesPath, dir)
		if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, map[string]any{"report": report, "runnerCosts": []map[string]any{
			{"producer": item.Registration.Runner, "attemptID": "before", "paidMilliseconds": 321, "source": "runner:before"},
		}})
	}
	episode := map[string]any{
		"pullRequest": input.PR, "base": input.Base, "baselineSHA256": input.BaselineSHA, "candidateSHA256": input.CandidateSHA,
		"snapshot": pop, "eligible": eligible, "observations": reports,
		"lineage": map[string]any{"cohort": "pilot", "enrolledAt": "2026-01-02T00:00:00Z"},
	}
	var archived struct {
		ControlComplete bool
		Exclusions      []string
		Checks          []struct {
			Identity    string `json:"registrationIdentity"`
			Finding     string
			Report      *live.Report
			RunnerCosts []struct{ PaidMilliseconds int }
		}
	}
	if err := runBenchmark(t, "archive", episode, &archived); err != nil {
		t.Fatal(err)
	}
	want := []string{"baseline failure", "newly exposed failure", "contradiction", "incomplete", "incomplete"}
	if archived.ControlComplete || len(archived.Exclusions) == 0 || len(archived.Checks) != len(want) {
		t.Fatalf("unexpected control coverage: %+v", archived)
	}
	for i, check := range archived.Checks {
		if check.Identity != receipts[i].Identity() || check.Finding != want[i] {
			t.Fatalf("row %d: %+v, want %s", i, check, want[i])
		}
	}
	broken := archived.Checks[1]
	if broken.Report == nil || len(broken.Report.Attempts) != 3 || len(broken.RunnerCosts) != 1 || broken.RunnerCosts[0].PaidMilliseconds != 321 {
		t.Fatalf("break evidence or known partial costs lost: %+v", broken)
	}
	episode["eligible"] = eligible[:len(eligible)-1]
	if err := runBenchmark(t, "archive", episode, &archived); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("omitted eligible check accepted: %v", err)
	}
}

func TestBenchmarkRunner(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	var r live.Request
	if err := json.NewDecoder(os.Stdin).Decode(&r); err != nil {
		t.Fatal(err)
	}
	makeAttempt := func(id, side, build, outcome string, output any) live.Attempt {
		return live.Attempt{ID: id, Side: side, RequestID: r.RequestID, Producer: r.Receipt.Registration.Runner,
			ProviderSHA: build, Consumer: r.Receipt.Registration.ConsumerRevision, Assertion: r.Receipt.Registration.AssertionRevision,
			Mode: "live", Config: r.Scenario.Config, Start: r.Scenario.Start, Outcome: outcome, Output: output}
	}
	before := makeAttempt("before", "baseline", r.BaselineSHA, "passed", "record")
	after := makeAttempt("after", "candidate", r.CandidateSHA, "failed", "empty")
	attempts := []live.Attempt{before, after}
	switch r.Receipt.Registration.ID {
	case "baseline":
		attempts[0].Outcome = "failed"
	case "break", "conflict":
		retry := after
		retry.ID = "retry"
		if r.Receipt.Registration.ID == "conflict" {
			retry.Outcome, retry.Output = "passed", "record"
		}
		attempts = append(attempts, retry)
	case "continuation":
		retry, interrupted := after, after
		retry.ID = "retry"
		interrupted.ID, interrupted.Outcome, interrupted.Output = "interrupted", "interrupted", nil
		attempts = append(attempts, interrupted, retry)
	case "other", "required", "setup", "unclassified":
		attempts[1].Outcome, attempts[1].Output = "passed", "record"
	case "interrupted":
		attempts[1].Outcome, attempts[1].Output = "interrupted", nil
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"attempts": attempts}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
