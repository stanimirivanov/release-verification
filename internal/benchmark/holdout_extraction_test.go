package benchmark_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkExtractsSyntheticHoldoutEvidence(t *testing.T) {
	input, intake := makeRetainedOfflineScorecardFixture(t)
	files := newHoldoutExtractionFixture(t, input, intake)
	if err := benchmark.Run(files.extractArgs(), strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := readFixtureFile(t, filepath.Join(files.out, "split.json")); !bytes.Equal(got, readFixtureFile(t, files.split)) {
		t.Fatal("extracted split differs from the original sealed split")
	}
	var got bytes.Buffer
	if err := benchmark.Run(files.scorecardArgs(), strings.NewReader(""), &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), directScorecard(t, input)) {
		t.Fatal("extracted evidence changed the manually assembled native scorecard")
	}
}

func TestBenchmarkRetainsMissingExtractedHoldoutCosts(t *testing.T) {
	input, intake := makeRetainedOfflineScorecardFixture(t)
	files := newHoldoutExtractionFixture(t, input, intake)
	costs := input["costs"].([]json.RawMessage)
	updateExtractionInventory(t, files, costs, func(rows []map[string]json.RawMessage) {
		delete(rows[0], "paidCosts")
	})
	input["costs"] = costs[1:]
	if err := benchmark.Run(files.extractArgs(), strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := benchmark.Run(files.scorecardArgs(), strings.NewReader(""), &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), directScorecard(t, input)) {
		t.Fatal("extracted evidence changed native scorecard treatment of a missing cost report")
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
	if result.Decision.CompleteHoldoutGroups != 1 || result.Decision.Recommendation != "retain deterministic selection" ||
		!slices.Contains(result.Decision.Reasons, "missing held-out evidence") {
		t.Fatalf("missing holdout costs did not block advancement: %+v", result.Decision)
	}
	if !slices.ContainsFunc(result.Episodes, func(episode struct{ EvidenceGaps []string }) bool {
		return slices.Contains(episode.EvidenceGaps, "paid holdout cost evidence missing")
	}) {
		t.Fatalf("missing holdout cost report was not recorded: %+v", result.Episodes)
	}
}

func TestBenchmarkChecksHoldoutPinsBeforeReadingPrivateIntake(t *testing.T) {
	input, intake := makeRetainedOfflineScorecardFixture(t)
	for _, tc := range []struct {
		name, diagnostic string
		mutate           func(*testing.T, holdoutExtractionFixture)
	}{
		{"altered freeze", "benchmark freeze does not match pinned SHA-256", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.freeze, `"version":1`, `"version":2`)
		}},
		{"altered digest", "benchmark freeze does not match pinned SHA-256", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.digest, input["freezeSHA256"].(string), strings.Repeat("a", 64))
		}},
		{"unsealed split", "expected the original sealed holdout split", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.split, `"holdoutSealed":true`, `"holdoutSealed":false`)
		}},
		{"mismatched split", "scorecard split does not match the pinned split", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.split, `"version":1`, `"version":2`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := newHoldoutExtractionFixture(t, input, intake)
			if err := os.Remove(files.intake); err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, files)
			rejectHoldoutExtraction(t, files, tc.diagnostic)
		})
	}
}

func TestBenchmarkRejectsConflictingSyntheticHoldoutEvidence(t *testing.T) {
	input, intake := makeRetainedOfflineScorecardFixture(t)
	costs := input["costs"].([]json.RawMessage)
	for _, tc := range []struct {
		name, diagnostic string
		mutate           func(*testing.T, holdoutExtractionFixture)
	}{
		{"owner intake", "expected a versioned synthetic intake result", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.intake, `"evidenceKind":"synthetic"`, `"evidenceKind":"owner"`)
		}},
		{"other intake split", "intake result does not match the pinned sealed split", func(t *testing.T, f holdoutExtractionFixture) {
			changeExtractionFile(t, f.intake, `"split":{"version":1`, `"split":{"version":2`)
		}},
		{"swapped archives", "invalid or duplicate pinned holdout inventory row", func(t *testing.T, f holdoutExtractionFixture) {
			updateExtractionInventory(t, f, costs, func(rows []map[string]json.RawMessage) {
				rows[0]["archive"], rows[1]["archive"] = rows[1]["archive"], rows[0]["archive"]
			})
		}},
		{"altered archive", "control evidence does not match the pinned holdout archive", func(t *testing.T, f holdoutExtractionFixture) {
			updateExtractionInventory(t, f, costs, func(rows []map[string]json.RawMessage) {
				rows[0]["archive"] = bytes.Replace(rows[0]["archive"], []byte(`"paidMilliseconds":`), []byte(`"paidMilliseconds":1`), 1)
			})
		}},
		{"swapped costs", "paid cost evidence must match the episode", func(t *testing.T, f holdoutExtractionFixture) {
			updateExtractionInventory(t, f, costs, func(rows []map[string]json.RawMessage) {
				rows[0]["paidCosts"], rows[1]["paidCosts"] = rows[1]["paidCosts"], rows[0]["paidCosts"]
			})
		}},
		{"foreign cost source", "paid overhead and attempt charges must come from the same owner telemetry", func(t *testing.T, f holdoutExtractionFixture) {
			updateExtractionInventory(t, f, costs, func(rows []map[string]json.RawMessage) {
				rows[0]["paidCosts"] = bytes.Replace(rows[0]["paidCosts"], []byte(intakeReference), []byte("sha256:"+strings.Repeat("f", 64)), 1)
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := newHoldoutExtractionFixture(t, input, intake)
			tc.mutate(t, files)
			rejectHoldoutExtraction(t, files, tc.diagnostic)
		})
	}
}

func changeExtractionFile(t *testing.T, path, original, changed string) {
	t.Helper()
	data := readFixtureFile(t, path)
	updated := bytes.Replace(data, []byte(original), []byte(changed), 1)
	if bytes.Equal(data, updated) {
		t.Fatalf("fixture has no %q in %s", original, path)
	}
	if err := os.WriteFile(path, updated, 0600); err != nil {
		t.Fatal(err)
	}
}

func updateExtractionInventory(t *testing.T, files holdoutExtractionFixture, costs []json.RawMessage, mutate func([]map[string]json.RawMessage)) {
	t.Helper()
	var intake map[string]json.RawMessage
	if err := json.Unmarshal(readFixtureFile(t, files.intake), &intake); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(intake["episodes"], &rows); err != nil {
		t.Fatal(err)
	}
	matched := make([]map[string]json.RawMessage, len(costs))
	for _, row := range rows {
		for i, cost := range costs {
			if bytes.Equal(row["paidCosts"], cost) {
				matched[i] = row
			}
		}
	}
	if len(matched) != 2 || matched[0] == nil || matched[1] == nil {
		t.Fatal("fixture did not supply two matched holdout inventory rows")
	}
	mutate(matched)
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	intake["episodes"] = data
	writeJSON(t, files.intake, intake)
}

func rejectHoldoutExtraction(t *testing.T, files holdoutExtractionFixture, diagnostic string) {
	t.Helper()
	err := benchmark.Run(files.extractArgs(), strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), diagnostic) {
		t.Fatalf("want %q, got %v", diagnostic, err)
	}
	if _, err := os.Lstat(files.out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid extraction published an output: %v", err)
	}
}

type holdoutExtractionFixture struct {
	freeze, digest, split, intake, out string
}

func newHoldoutExtractionFixture(t *testing.T, input map[string]any, intake json.RawMessage) holdoutExtractionFixture {
	t.Helper()
	dir := t.TempDir()
	files := holdoutExtractionFixture{freeze: filepath.Join(dir, "freeze.json"), digest: filepath.Join(dir, "freeze.sha256"),
		split: filepath.Join(dir, "split.json"), intake: filepath.Join(dir, "intake.json"), out: filepath.Join(dir, "holdout")}
	for _, file := range []struct {
		path string
		data []byte
	}{
		{files.freeze, input["freeze"].(json.RawMessage)},
		{files.digest, []byte(input["freezeSHA256"].(string) + "\n")},
		{files.split, append(bytes.Clone(input["split"].(json.RawMessage)), '\n')},
		{files.intake, intake},
	} {
		if err := os.WriteFile(file.path, file.data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func (f holdoutExtractionFixture) extractArgs() []string {
	return []string{"extract-holdout", "--freeze", f.freeze, "--freeze-sha256", f.digest, "--split", f.split,
		"--intake", f.intake, "--out", f.out}
}

func (f holdoutExtractionFixture) scorecardArgs() []string {
	return []string{"scorecard-offline", "--freeze", f.freeze, "--freeze-sha256", f.digest,
		"--split", filepath.Join(f.out, "split.json"), "--archives", filepath.Join(f.out, "holdout-archives.json"),
		"--costs", filepath.Join(f.out, "holdout-costs.json"), "--independent-pairs", filepath.Join(f.out, "independent-pairs.json")}
}
