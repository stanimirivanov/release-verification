package benchmark_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkRehearsesSyntheticIntakeToScorecard(t *testing.T) {
	decisions := decisionFixtureBinary(t)
	scheduler := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if scheduler == "" {
		t.Fatal("set RV_ARGUS_ORDERED_SCHEDULE to the reviewed local scheduler for this fixture")
	}

	input, reviews := syntheticFreezeIntake(t)
	input["independentPairs"] = append(reviews, map[string]string{
		"pair": intakeMicrocks + " → " + intakeRV, "source": intakeReference,
	})
	intakeInput := decisionFixtureJSON(t, input)
	var first []byte
	var retained holdoutExtractionFixture
	for run := range 2 {
		intake := runFreezeIntakeFixture(t, intakeInput)
		fixture := writeDecisionBatchFixture(t, decisions, intake)
		files := retainSyntheticScorecardInputs(t, fixture, scheduler)
		var scorecard bytes.Buffer
		if err := extractAndScoreSyntheticHoldout(files, &scorecard); err != nil {
			t.Fatal(err)
		}
		if run == 0 {
			first = scorecard.Bytes()
			retained = files
		} else if !bytes.Equal(first, scorecard.Bytes()) {
			t.Fatal("repeating the synthetic intake-to-scorecard rehearsal changed the scorecard")
		}
	}

	wantPairs := []string{intakeMicrocks + " → " + intakeRV, intakePerfeng + " → " + intakeArgus}
	type coverage struct {
		PRGroups, PRGroupsWithConfirmedFinding int
	}
	var result struct {
		Decision struct {
			CompleteHoldoutGroups, ConfirmedHoldoutGroups int
			QualifiedIndependentPairs                     []string
		}
		Caps map[string]struct {
			ByPair map[string]struct{ All coverage }
		}
	}
	decodeRankingFixture(t, first, &result)
	if result.Decision.CompleteHoldoutGroups != 2 || result.Decision.ConfirmedHoldoutGroups != 2 ||
		!slices.Equal(result.Decision.QualifiedIndependentPairs, wantPairs) {
		t.Fatalf("expected two complete and confirmed groups from %v, got %+v", wantPairs, result.Decision)
	}
	for _, pair := range wantPairs {
		if got := result.Caps["50"].ByPair[pair].All; got != (coverage{PRGroups: 1, PRGroupsWithConfirmedFinding: 1}) {
			t.Errorf("expected one complete and confirmed held-out group for %s at the primary cap, got %+v", pair, got)
		}
	}
	t.Run("mismatched_freeze_digest", func(t *testing.T) {
		files := retained
		files.digest = filepath.Join(t.TempDir(), "other-freeze.sha256")
		if err := os.WriteFile(files.digest, []byte(strings.Repeat("a", 64)+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		assertSyntheticScorecardBlocked(t, files, "benchmark freeze does not match pinned SHA-256")
	})
	t.Run("mismatched_sealed_split", func(t *testing.T) {
		files := retained
		files.split = filepath.Join(t.TempDir(), "other-sealed-split.json")
		if err := os.WriteFile(files.split, readFixtureFile(t, retained.split), 0600); err != nil {
			t.Fatal(err)
		}
		changeExtractionFile(t, files.split, `"version":1`, `"version":2`)
		assertSyntheticScorecardBlocked(t, files, "scorecard split does not match the pinned split")
	})
}

func retainSyntheticScorecardInputs(t *testing.T, fixture decisionBatchFixture, scheduler string) holdoutExtractionFixture {
	t.Helper()
	frozenDir := freezeExtractedProjection(t, fixture, scheduler)
	var intake struct{ Split json.RawMessage }
	decodeRankingFixture(t, fixture.private, &intake)
	dir := t.TempDir()
	files := holdoutExtractionFixture{
		freeze: filepath.Join(frozenDir, "freeze.json"), digest: filepath.Join(dir, "retained-freeze.sha256"),
		split: filepath.Join(dir, "sealed-split.json"), intake: filepath.Join(dir, "intake-result.json"), out: filepath.Join(dir, "holdout"),
	}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{files.digest, readFixtureFile(t, filepath.Join(frozenDir, "freeze.sha256"))},
		{files.split, intake.Split},
		{files.intake, fixture.private},
	} {
		if err := os.WriteFile(file.path, file.data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func extractAndScoreSyntheticHoldout(files holdoutExtractionFixture, scorecard io.Writer) error {
	if err := benchmark.Run(files.extractArgs(), nil, io.Discard); err != nil {
		return fmt.Errorf("extract-holdout: %w", err)
	}
	return benchmark.Run(files.scorecardArgs(), nil, scorecard)
}

func assertSyntheticScorecardBlocked(t *testing.T, files holdoutExtractionFixture, diagnostic string) {
	t.Helper()
	files.out = filepath.Join(t.TempDir(), "holdout")
	var scorecard bytes.Buffer
	err := extractAndScoreSyntheticHoldout(files, &scorecard)
	if err == nil || !strings.Contains(err.Error(), "extract-holdout: "+diagnostic) {
		t.Fatalf("expected holdout extraction to reject the mismatched pin with %q, got %v", diagnostic, err)
	}
	if scorecard.Len() != 0 {
		t.Fatal("mismatched pin produced a scorecard")
	}
	if _, err := os.Lstat(files.out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatched pin published holdout evidence: %v", err)
	}
}
