package benchmark_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkExtractsSyntheticFreezeProjection(t *testing.T) {
	fixture := makeFreezeIntakeFixture(t)
	for _, token := range []string{"9007199254740993", "1E+02"} {
		if !bytes.Contains(fixture.Projection, []byte(token)) {
			t.Fatalf("native intake projection lacks the original number token %s", token)
		}
	}
	var output bytes.Buffer
	if err := benchmark.Run([]string{"extract-freeze-projection"}, bytes.NewReader(fixture.Private), &output); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), append(bytes.Clone(fixture.Projection), '\n')) {
		t.Fatal("extractor did not emit the original sealed projection bytes")
	}
}

func TestBenchmarkConsumesExtractedFreezeProjection(t *testing.T) {
	binary := decisionFixtureBinary(t)
	scheduler := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if scheduler == "" {
		t.Fatal("set RV_ARGUS_ORDERED_SCHEDULE to the reviewed local scheduler for this fixture")
	}
	frozenDir := freezeExtractedProjection(t, newDecisionBatchFixture(t, binary), scheduler)
	if len(readFixtureFile(t, filepath.Join(frozenDir, "freeze.sha256"))) == 0 {
		t.Fatal("native freeze did not publish its digest from the extracted projection")
	}
}

func freezeExtractedProjection(t *testing.T, fixture decisionBatchFixture, scheduler string) string {
	t.Helper()
	var output bytes.Buffer
	if err := benchmark.Run([]string{"extract-freeze-projection"}, bytes.NewReader(fixture.private), &output); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	projectionPath := filepath.Join(dir, "extracted-projection.json")
	if err := os.WriteFile(projectionPath, output.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	fixture.args[slices.Index(fixture.args, "--projection")+1] = projectionPath
	if err := benchmark.Run(fixture.args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	schedulerPath, frozenDir := filepath.Join(dir, "scheduler.json"), filepath.Join(dir, "freeze")
	writeJSON(t, schedulerPath, map[string]any{
		"executable": scheduler, "sha256": fixtureDigest(string(readFixtureFile(t, scheduler))),
		"producerRevision": reviewedSchedulerRevision, "timeoutMilliseconds": 2000,
		"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1",
	})
	freezeArgs := []string{"freeze-intake", "--projection", projectionPath, "--policies", filepath.Join(fixture.out, "policies.json"),
		"--scheduler", schedulerPath, "--out", frozenDir}
	if err := benchmark.Run(freezeArgs, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	return frozenDir
}

func TestBenchmarkRejectsInvalidFreezeProjection(t *testing.T) {
	fixture := makeFreezeIntakeFixture(t)
	var inventory struct {
		Split struct {
			Groups []struct {
				Split    string
				Episodes []struct{ ID string }
			}
		}
		Episodes []struct {
			ID                 string
			Archive, PaidCosts json.RawMessage
		}
	}
	decodeRankingFixture(t, fixture.Private, &inventory)
	holdout := map[string]bool{}
	for _, group := range inventory.Split.Groups {
		if group.Split != "holdout" {
			continue
		}
		for _, episode := range group.Episodes {
			holdout[episode.ID] = true
		}
	}
	var heldArchive, heldCosts json.RawMessage
	for _, episode := range inventory.Episodes {
		if holdout[episode.ID] {
			heldArchive, heldCosts = episode.Archive, episode.PaidCosts
			break
		}
	}
	if len(heldArchive) == 0 || len(heldCosts) == 0 {
		t.Fatal("expected retained holdout archive and paid costs in synthetic intake")
	}
	for _, tc := range []struct {
		name, reason string
		change       func(*testing.T, map[string]json.RawMessage)
	}{
		{"owner intake", "expected a versioned synthetic intake result", func(_ *testing.T, result map[string]json.RawMessage) {
			result["evidenceKind"] = json.RawMessage(`"owner"`)
		}},
		{"missing projection", "expected a freeze evidence object", func(_ *testing.T, result map[string]json.RawMessage) {
			delete(result, "freezeEvidence")
		}},
		{"invalid projection", "invalid freeze projection", func(_ *testing.T, result map[string]json.RawMessage) {
			result["freezeEvidence"] = json.RawMessage(`{"episodes":[]}`)
		}},
		{"unsealed projection", "expected a sealed holdout split", func(_ *testing.T, result map[string]json.RawMessage) {
			result["freezeEvidence"] = bytes.Replace(result["freezeEvidence"], []byte(`"holdoutSealed":true`), []byte(`"holdoutSealed":false`), 1)
		}},
		{"mismatched split", "split does not match the original sealed intake split", func(_ *testing.T, result map[string]json.RawMessage) {
			result["split"] = bytes.Replace(result["split"], []byte(`"version":1`), []byte(`"version":2`), 1)
		}},
		{"changed archive output", "does not match the pinned complete control", func(_ *testing.T, result map[string]json.RawMessage) {
			result["freezeEvidence"] = bytes.Replace(result["freezeEvidence"], []byte(`9007199254740993`), []byte(`9007199254740992`), 1)
		}},
		{"injected holdout archive", "holdout archive", func(t *testing.T, result map[string]json.RawMessage) {
			appendProjectedEvidence(t, result, "archives", heldArchive)
		}},
		{"injected holdout costs", "holdout paid costs", func(t *testing.T, result map[string]json.RawMessage) {
			appendProjectedEvidence(t, result, "calibrationCosts", heldCosts)
		}},
		{"relabeled holdout costs", "calibration costs do not match the retained intake", func(t *testing.T, result map[string]json.RawMessage) {
			var projection map[string]json.RawMessage
			decodeRankingFixture(t, result["freezeEvidence"], &projection)
			var retained []struct{ Episode string }
			decodeRankingFixture(t, projection["calibrationCosts"], &retained)
			var cost map[string]json.RawMessage
			decodeRankingFixture(t, heldCosts, &cost)
			cost["episode"] = decisionFixtureJSON(t, retained[0].Episode)
			projection["calibrationCosts"] = decisionFixtureJSON(t, []map[string]json.RawMessage{cost})
			result["freezeEvidence"] = decisionFixtureJSON(t, projection)
		}},
		{"projected enrollment completion", "completion time must be sealed in projected policy enrollment", func(_ *testing.T, result map[string]json.RawMessage) {
			result["freezeEvidence"] = bytes.Replace(result["freezeEvidence"], []byte(`"enrollment":{"pullRequest"`),
				[]byte(`"enrollment":{"completedAt":"2026-01-30T00:00:00Z","pullRequest"`), 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result map[string]json.RawMessage
			decodeRankingFixture(t, fixture.Private, &result)
			tc.change(t, result)
			var output bytes.Buffer
			err := benchmark.Run([]string{"extract-freeze-projection"}, bytes.NewReader(decisionFixtureJSON(t, result)), &output)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("expected %q, got %v", tc.reason, err)
			}
			if output.Len() != 0 {
				t.Fatal("invalid intake result emitted a freeze projection")
			}
		})
	}
}

func appendProjectedEvidence(t *testing.T, result map[string]json.RawMessage, field string, added json.RawMessage) {
	t.Helper()
	var projection map[string]json.RawMessage
	decodeRankingFixture(t, result["freezeEvidence"], &projection)
	var values []json.RawMessage
	decodeRankingFixture(t, projection[field], &values)
	projection[field] = decisionFixtureJSON(t, append(values, added))
	result["freezeEvidence"] = decisionFixtureJSON(t, projection)
}
