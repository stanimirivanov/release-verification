package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReduceStagingRejectsWrongSourceDigest(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.json")
	const original = "{}\n"
	if err := os.WriteFile(source, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "reduction")
	err := run([]string{"reduce-staging", "--bundle", source, "--sha256", strings.Repeat("a", 64),
		"--duplicate-baseline", filepath.Join(dir, "duplicate"), "--runner", filepath.Join(dir, "argus"), "--out", out})
	if err == nil || !strings.Contains(err.Error(), "bundle digest mismatch") {
		t.Fatalf("want source digest failure, got %v", err)
	}
	var report struct{ Status, Stage, SourceBundleSHA256 string }
	readStagingJSON(t, filepath.Join(out, "reduction.json"), &report)
	if report.Status != "incomplete" || report.Stage != "bundle identity" || report.SourceBundleSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("unexpected report %+v", report)
	}
	if _, err := os.Stat(filepath.Join(out, "accepted-bundle.json")); !os.IsNotExist(err) {
		t.Fatalf("accepted bundle should be absent, got %v", err)
	}
	retained, err := os.ReadFile(source)
	if err != nil || string(retained) != original {
		t.Fatalf("source bundle changed: %q, %v", retained, err)
	}
}

func TestReduceStagingWithPinnedReader(t *testing.T) {
	capture, duplicate, runner := os.Getenv("RV_STAGING_COMPARISON"), os.Getenv("RV_STAGING_DUPLICATE_BASELINE"), os.Getenv("RV_STAGING_READER")
	if capture == "" || duplicate == "" || runner == "" {
		t.Skip("requires the stopped staging comparison, a duplicate baseline capture, and its pinned HTTP Argus runner")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.json")
	if err := run([]string{"package-staging", "--comparison", "--capture", capture, "--out", source}); err != nil {
		t.Fatal(err)
	}
	digest := stagingReductionFileSHA(t, source)
	out := filepath.Join(dir, "reduction")
	if err := run([]string{"reduce-staging", "--bundle", source, "--sha256", digest,
		"--duplicate-baseline", duplicate, "--runner", runner, "--out", out}); err != nil {
		t.Fatal(err)
	}
	type traversedRequest struct{ Method, Path, RawQuery, ResponseSHA256 string }
	var report struct {
		Status, Stage, SourceBundleSHA256, AcceptedBundleSHA256 string
		InputExchanges, RetainedExchanges                       int
		Retained                                                map[string]struct {
			Exchanges, Resources int
			Reason               string
		}
		DuplicateBaseline struct {
			Outcome, HARSHA256 string
			Exchanges          int
		}
		BaselineResourceTrial struct {
			Outcome, FixtureSHA256, DeclaredCatalogSHA256, RemovedResourceID string
			DeclaredResources, ServedResources, RunnerExitCode               int
			Requests                                                         []traversedRequest
			ClosedTransport                                                  struct{ BaselineAgreement, TrialOutcome string }
		}
	}
	readStagingJSON(t, filepath.Join(out, "reduction.json"), &report)
	if report.Status != "verified" || report.Stage != "complete" || report.SourceBundleSHA256 != digest ||
		report.AcceptedBundleSHA256 != digest || report.InputExchanges != 10 || report.RetainedExchanges != 7 ||
		report.DuplicateBaseline.Outcome != "removed" || report.DuplicateBaseline.Exchanges != 3 || len(report.DuplicateBaseline.HARSHA256) != 64 {
		t.Fatalf("unexpected reduction evidence %+v", report)
	}
	acceptedPath := filepath.Join(out, "accepted-bundle.json")
	if stagingReductionFileSHA(t, acceptedPath) != digest || stagingReductionFileSHA(t, source) != digest {
		t.Fatal("expected the source and retained assertion bytes to stay identical")
	}
	var comparison struct {
		Status, BundleSHA256 string
		Cases                map[string]struct {
			Status, ReplayAgreement, ReplayProtocol string
			Observation                             struct {
				Outcome string
				Output  json.RawMessage
			}
			Requests []traversedRequest
		}
	}
	readStagingJSON(t, filepath.Join(out, "accepted-replay.json"), &comparison)
	if comparison.Status != "verified" || comparison.BundleSHA256 != digest || len(comparison.Cases) != 4 {
		t.Fatalf("unexpected accepted replay %+v", comparison)
	}
	for name, want := range map[string]struct {
		exchanges, resources int
		outcome              string
	}{"baseline": {3, 208, "passed"}, "candidate": {2, 200, "failed"},
		"baseline-control": {1, 8, "passed"}, "candidate-control": {1, 8, "passed"}} {
		retained, got := report.Retained[name], comparison.Cases[name]
		if retained.Exchanges != want.exchanges || retained.Resources != want.resources || retained.Reason == "" ||
			len(got.Requests) != want.exchanges || got.Status != "verified" || got.ReplayAgreement != "agreed" ||
			got.ReplayProtocol != "http" || got.Observation.Outcome != want.outcome {
			t.Fatalf("%s retained %+v and replayed %+v", name, retained, got)
		}
	}
	if got := comparison.Cases["candidate"].Observation.Output; !strings.Contains(string(got), `"catalog":"rejected incomplete snapshot"`) {
		t.Fatalf("candidate rejection lacks evidence that no catalog was returned: %s", got)
	}
	trial := report.BaselineResourceTrial
	trialPath := filepath.Join(out, "baseline-resource-trial.json")
	if trial.Outcome != "rejected" || trial.RunnerExitCode != 1 || trial.DeclaredResources != 208 ||
		trial.ClosedTransport.BaselineAgreement != "agreed" || trial.ClosedTransport.TrialOutcome != "rejected" ||
		trial.ServedResources != 207 || trial.RemovedResourceID != "pilot-env-99" ||
		trial.DeclaredCatalogSHA256 != "66f4993003178b784d8d919b69e533929da61e613c450067d19c911d36f6ad4f" ||
		trial.FixtureSHA256 != stagingReductionFileSHA(t, trialPath) || trial.FixtureSHA256 == digest || len(trial.Requests) != 3 {
		t.Fatalf("unexpected rejected trial %+v", trial)
	}
	for i, req := range trial.Requests {
		original := comparison.Cases["baseline"].Requests[i]
		if req.Method != original.Method || req.Path != original.Path || req.RawQuery != original.RawQuery ||
			(req.ResponseSHA256 == original.ResponseSHA256) == (i == 0) {
			t.Fatalf("trial changed the wrong exchange at page %d: %+v, original %+v", i+1, req, original)
		}
	}
}

func stagingReductionFileSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
