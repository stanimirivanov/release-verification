package benchmark_test

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkBuildsSyntheticDecisionPolicyBatch(t *testing.T) {
	binary := decisionFixtureBinary(t)
	scheduler := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if scheduler == "" {
		t.Fatal("set RV_ARGUS_ORDERED_SCHEDULE to the reviewed local scheduler for this fixture")
	}
	fixture := newDecisionBatchFixture(t, binary)
	if err := benchmark.Run(fixture.args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(fixture.out, "policies.json")
	var policies []json.RawMessage
	if err := json.Unmarshal(readFixtureFile(t, policyPath), &policies); err != nil {
		t.Fatal(err)
	}
	if len(policies) != len(fixture.episodes) {
		t.Fatalf("batch has %d policies, want %d", len(policies), len(fixture.episodes))
	}
	for i, episode := range fixture.episodes {
		if err := benchmark.Run(episode.args, strings.NewReader(""), io.Discard); err != nil {
			t.Fatal(err)
		}
		batchDir := filepath.Join(fixture.out, "episodes", strconv.Itoa(i+1))
		compareDecisionEvidence(t, episode.out, batchDir)
		wantPolicy := bytes.TrimSuffix(readFixtureFile(t, filepath.Join(episode.out, "policy.json")), []byte("\n"))
		if !bytes.Equal(policies[i], wantPolicy) {
			t.Fatalf("policy %d does not preserve the individual decision for %q", i+1, episode.target.ID)
		}
	}
	freezeArgs, frozenDir := freezeIntakeArgs(t, fixture.projection, policies, map[string]any{
		"executable": scheduler, "sha256": fixtureDigest(string(readFixtureFile(t, scheduler))),
		"producerRevision": reviewedSchedulerRevision, "timeoutMilliseconds": 2000,
		"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1",
	})
	freezeArgs[slices.Index(freezeArgs, "--policies")+1] = policyPath
	if err := benchmark.Run(freezeArgs, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(readFixtureFile(t, filepath.Join(frozenDir, "freeze.sha256"))) == 0 {
		t.Fatal("native freeze did not publish its digest")
	}
}

func TestBenchmarkRejectsInvalidDecisionPolicyBatch(t *testing.T) {
	binary := decisionFixtureBinary(t)
	for _, tc := range []struct {
		name, reason string
		modify       func(*testing.T, decisionBatchFixture) []map[string]string
	}{
		{"empty", "expected a scheduled calibration or holdout episode", func(t *testing.T, fixture decisionBatchFixture) []map[string]string {
			writeJSON(t, fixture.args[slices.Index(fixture.args, "--projection")+1], map[string]any{
				"evidenceKind": "synthetic", "split": map[string]any{"holdoutSealed": true},
			})
			return []map[string]string{}
		}},
		{"missing", "missing decision policy inputs", func(_ *testing.T, fixture decisionBatchFixture) []map[string]string {
			return fixture.rows[1:]
		}},
		{"duplicate", "decision policy inputs duplicate episode", func(_ *testing.T, fixture decisionBatchFixture) []map[string]string {
			return append(fixture.rows, fixture.rows[0])
		}},
		{"unrelated", "decision policy inputs name an unrelated episode", func(t *testing.T, fixture decisionBatchFixture) []map[string]string {
			last := fixture.episodes[len(fixture.episodes)-1]
			last.review["policy"].(map[string]any)["episode"] = "unrelated-synthetic-episode"
			writeJSON(t, last.reviewPath, last.review)
			return fixture.rows
		}},
		{"swapped_history", "complete reviewed pre-cutoff controls", func(_ *testing.T, fixture decisionBatchFixture) []map[string]string {
			// The last projected target gets the first target's training index. The earlier targets are valid.
			fixture.rows[0]["trainingIndex"] = fixture.rows[len(fixture.rows)-1]["trainingIndex"]
			return fixture.rows
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newDecisionBatchFixture(t, binary)
			writeJSON(t, fixture.manifest, tc.modify(t, fixture))
			err := benchmark.Run(fixture.args, strings.NewReader(""), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("wanted %q, got %v", tc.reason, err)
			}
			if tc.name == "swapped_history" && !strings.Contains(err.Error(), fixture.episodes[len(fixture.episodes)-1].target.ID) {
				t.Fatalf("expected the last projected target to fail: %v", err)
			}
			if _, err := os.Lstat(fixture.out); !os.IsNotExist(err) {
				t.Fatalf("rejected inputs published a batch: %v", err)
			}
		})
	}
}

type decisionBatchFixture struct {
	args          []string
	manifest, out string
	rows          []map[string]string
	episodes      []decisionPolicyFixture
	projection    json.RawMessage
	private       json.RawMessage
}

func newDecisionBatchFixture(t *testing.T, binary string) decisionBatchFixture {
	t.Helper()
	return writeDecisionBatchFixture(t, binary, makeFreezeIntakeFixture(t))
}

func writeDecisionBatchFixture(t *testing.T, binary string, intake freezeIntakeFixture) decisionBatchFixture {
	t.Helper()
	dir := t.TempDir()
	fixture := decisionBatchFixture{projection: intake.Projection, private: intake.Private, manifest: filepath.Join(dir, "manifest.json"), out: filepath.Join(dir, "batch")}
	var projected struct {
		Split             json.RawMessage
		Archives          []json.RawMessage
		PolicyEnrollments []struct {
			Episode    string
			Enrollment json.RawMessage
		}
	}
	if err := json.Unmarshal(intake.Projection, &projected); err != nil {
		t.Fatal(err)
	}
	var split struct {
		Groups []struct {
			Split    string
			Episodes []decisionEpisodeFixture
		}
	}
	if err := json.Unmarshal(projected.Split, &split); err != nil {
		t.Fatal(err)
	}
	all := map[string]decisionEpisodeFixture{}
	var calibration, holdout decisionEpisodeFixture
	for _, group := range split.Groups {
		for _, episode := range group.Episodes {
			all[episode.ID] = episode
			switch group.Split {
			case "calibration":
				calibration = episode
			case "holdout":
				holdout = episode
			}
		}
	}
	if calibration.ID == "" || holdout.ID == "" || !calibration.FeatureCutoff.Before(holdout.FeatureCutoff) ||
		slices.Equal(calibration.History, holdout.History) {
		t.Fatal("fixture needs different calibration and holdout histories and cutoffs")
	}
	archives := map[string]fixtureControl{}
	for _, archive := range projected.Archives {
		archives[benchmarkEpisodeID(t, archive)] = fixtureControlIdentity(t, archive)
	}
	for _, pin := range projected.PolicyEnrollments {
		episode := writeDecisionPolicyFixture(t, decisionPolicyFixture{intake: intake, target: all[pin.Episode]},
			binary, fixtureControlIdentity(t, pin.Enrollment), func(id string) (fixtureControl, decisionEpisodeFixture) {
				return archives[id], all[id]
			})
		fixture.episodes = append(fixture.episodes, episode)
		paths := map[string]string{}
		for key, flag := range map[string]string{"review": "--review", "request": "--request", "trainingIndex": "--training-index", "constraints": "--constraints"} {
			path, err := filepath.Rel(dir, episode.args[slices.Index(episode.args, flag)+1])
			if err != nil {
				t.Fatal(err)
			}
			paths[key] = path
		}
		fixture.rows = append(fixture.rows, paths)
	}
	// The manifest is intentionally out of order. Output follows projection order.
	slices.Reverse(fixture.rows)
	writeJSON(t, fixture.manifest, fixture.rows)
	projectionPath := filepath.Join(dir, "projection.json")
	writeJSON(t, projectionPath, fixture.projection)
	fixture.args = []string{"decision-policy-batch", "--projection", projectionPath, "--manifest", fixture.manifest,
		"--predictive-decisions", binary, "--executable-sha256", fixtureDigest(string(readFixtureFile(t, binary))), "--out", fixture.out}
	return fixture
}

func compareDecisionEvidence(t *testing.T, individual, batched string) {
	t.Helper()
	if err := fs.WalkDir(os.DirFS(individual), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		want := readFixtureFile(t, filepath.Join(individual, path))
		got := readFixtureFile(t, filepath.Join(batched, path))
		if !bytes.Equal(want, got) {
			t.Errorf("batch artifact %s differs from the individual run", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
