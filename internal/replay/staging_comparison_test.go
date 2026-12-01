package replay

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stanimirivanov/release-verification/internal/microcksfixture"
)

func TestStagingComparisonKeepsLiveFindingAfterImportFailure(t *testing.T) {
	capture, runner := os.Getenv("RV_STAGING_COMPARISON"), os.Getenv("RV_STAGING_READER")
	if capture == "" || runner == "" {
		t.Skip("requires a stopped four-traversal staging capture and its pinned Argus runner")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.json")
	if err := packageStagingComparison(capture, path); err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	calls := 0
	importFailure := errors.New("forced Microcks import failure")
	simulate := func(ctx context.Context, artifacts []microcksfixture.Artifact, run func(*http.Client, string) error) error {
		calls++
		if calls == 2 {
			return importFailure
		}
		return microcksfixture.RunIsolated(ctx, artifacts, run)
	}
	out := filepath.Join(dir, "report.json")
	report := stagingComparisonReport{Status: "incomplete", BundleSHA: SHA256(bundle)}
	err = runStagingComparison(t.Context(), bundle, runner, out, time.Now().UTC(), &report, simulate)
	if !errors.Is(err, importFailure) || calls != 4 {
		t.Fatalf("expected all four simulation attempts and candidate import failure, got %d attempts (%v)", calls, err)
	}
	saved, err := os.ReadFile(out)
	if err != nil || decodeStaging(saved, &report) != nil {
		t.Fatalf("read saved comparison report: %v", err)
	}
	if report.Status != "incomplete" || report.LiveFinding != "newly exposed failure" || len(report.Cases) != 4 {
		t.Fatalf("unexpected comparison evidence %+v", report)
	}
	for name, got := range report.Cases {
		if name == "candidate" {
			if got.Status != "incomplete" || got.Stage != "Microcks startup and import" || got.Agreement != "unavailable" ||
				got.LiveOutcome != "failed" || got.Observation != nil {
				t.Fatalf("candidate should keep its live outcome without verified replay: %+v", got)
			}
			continue
		}
		if got.Status != "verified" || got.Agreement != "agreed" {
			t.Fatalf("%s replay should still be verified: %+v", name, got)
		}
	}
}
