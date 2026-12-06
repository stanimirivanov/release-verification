package benchmark_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

const reviewedSchedulerRevision = "34c87e39e546a3d5a6718b17862bae36c4f33878"

type freezeIntakeFixture struct {
	Private           json.RawMessage
	Projection        json.RawMessage
	Policies          []map[string]any
	NativeFreezeInput map[string]any
}

func makeFreezeIntakeFixture(t *testing.T) freezeIntakeFixture {
	t.Helper()
	input, _ := syntheticFreezeIntake(t)
	return runFreezeIntakeFixture(t, decisionFixtureJSON(t, input))
}

func runFreezeIntakeFixture(t *testing.T, input []byte) freezeIntakeFixture {
	t.Helper()
	var output bytes.Buffer
	if err := benchmark.Run([]string{"intake"}, bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	fixture := freezeIntakeFixture{Private: output.Bytes()}
	var private struct{ FreezeEvidence json.RawMessage }
	if err := json.Unmarshal(fixture.Private, &private); err != nil {
		t.Fatal(err)
	}
	fixture.Projection = private.FreezeEvidence
	var projection struct {
		Split             json.RawMessage
		Archives          []json.RawMessage
		CalibrationCosts  []json.RawMessage
		PolicyEnrollments []struct {
			Episode    string
			Enrollment map[string]any
		}
	}
	if err := json.Unmarshal(fixture.Projection, &projection); err != nil {
		t.Fatal(err)
	}
	var nativePolicies []map[string]any
	for _, pin := range projection.PolicyEnrollments {
		fixture.Policies = append(fixture.Policies, fixtureReviewedPolicy(pin.Episode, pin.Enrollment))
		nativePolicy := fixtureReviewedPolicy(pin.Episode, pin.Enrollment)
		nativePolicy["enrollment"] = pin.Enrollment
		nativePolicies = append(nativePolicies, nativePolicy)
	}
	fixture.NativeFreezeInput = map[string]any{"split": projection.Split, "archives": projection.Archives,
		"calibrationCosts": projection.CalibrationCosts, "policies": nativePolicies}
	return fixture
}

func freezeIntakeArgs(t *testing.T, projection, policies, scheduler any) ([]string, string) {
	t.Helper()
	dir := t.TempDir()
	projectionPath, policiesPath, schedulerPath := filepath.Join(dir, "projection.json"), filepath.Join(dir, "policies.json"), filepath.Join(dir, "scheduler.json")
	writeJSON(t, projectionPath, projection)
	writeJSON(t, policiesPath, policies)
	writeJSON(t, schedulerPath, scheduler)
	out := filepath.Join(dir, "freeze")
	return []string{"freeze-intake", "--projection", projectionPath, "--policies", policiesPath,
		"--scheduler", schedulerPath, "--out", out}, out
}

func TestBenchmarkFreezesSyntheticIntakeWithPinnedLocalScheduler(t *testing.T) {
	fixture := makeFreezeIntakeFixture(t)
	binary := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	scheduler := map[string]any{}
	if binary != "" {
		data, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		scheduler = map[string]any{"executable": binary, "sha256": fmt.Sprintf("%x", sha256.Sum256(data)),
			"timeoutMilliseconds": 2000, "producerRevision": reviewedSchedulerRevision,
			"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1"}
	}
	args, out := freezeIntakeArgs(t, fixture.Projection, fixture.Policies, scheduler)
	err := benchmark.Run(args, strings.NewReader(""), io.Discard)
	if runtime.GOOS != "linux" {
		if err == nil || !strings.Contains(err.Error(), "publishing an intake freeze requires Linux") {
			t.Fatalf("expected Linux support to be checked before scheduler validation: %v", err)
		}
		return
	}
	if binary == "" {
		if err == nil || !strings.Contains(err.Error(), "scheduler needs a pinned Argus") {
			t.Fatalf("the sealed synthetic projection did not reach native scheduler validation: %v", err)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid scheduler published an output: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	fixture.NativeFreezeInput["scheduler"] = scheduler
	var nativeFreeze json.RawMessage
	if err := runBenchmark(t, "freeze", fixture.NativeFreezeInput, &nativeFreeze); err != nil {
		t.Fatal(err)
	}
	var files = map[string][]byte{
		"freeze.json":   append(bytes.Clone(nativeFreeze), '\n'),
		"freeze.sha256": []byte(fmt.Sprintf("%x\n", sha256.Sum256(nativeFreeze))),
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(out, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s differs from the native freeze: %v", name, err)
		}
	}
	second := out + "-rerun"
	args[len(args)-1] = second
	if err := benchmark.Run(args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(second, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s changed on repeat: %v", name, err)
		}
	}
}

func TestBenchmarkRejectsUnavailableFreezeDestinationBeforeScheduling(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("publishing an intake freeze requires Linux")
	}
	fixture := makeFreezeIntakeFixture(t)
	args, out := freezeIntakeArgs(t, fixture.Projection, fixture.Policies, map[string]any{})
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	regularFile := filepath.Join(filepath.Dir(out), "file")
	if err := os.WriteFile(regularFile, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	danglingLink := filepath.Join(filepath.Dir(out), "dangling-link")
	if err := os.Symlink("missing", danglingLink); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target string
		want         error
	}{
		{"occupied directory", out, os.ErrExist},
		{"occupied symlink", danglingLink, os.ErrExist},
		{"missing parent", filepath.Join(out, "missing", "result"), os.ErrNotExist},
		{"regular file parent", filepath.Join(regularFile, "result"), os.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args[len(args)-1] = tc.target
			if err := benchmark.Run(args, strings.NewReader(""), io.Discard); !errors.Is(err, tc.want) {
				t.Fatalf("expected destination error %v before scheduler validation, got %v", tc.want, err)
			}
		})
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatalf("handoff modified the existing directory: %v", err)
	}
}

func TestBenchmarkRejectsUnsealedIntakeEvidenceAndPolicyJoins(t *testing.T) {
	fixture := makeFreezeIntakeFixture(t)
	var private struct {
		Episodes []struct {
			ID                 string
			Archive, PaidCosts json.RawMessage
		}
	}
	if err := json.Unmarshal(fixture.Private, &private); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, diagnostic string
		change           func(*intakeHandoffFiles)
	}{
		{"full private intake result", "invalid intake projection", func(in *intakeHandoffFiles) {
			in.projection = fixture.Private
		}},
		{"duplicate projection member", "invalid intake projection", func(in *intakeHandoffFiles) {
			in.projection = json.RawMessage(bytes.Replace(fixture.Projection, []byte(`"holdoutSealed":true`),
				[]byte(`"holdoutSealed":false,"holdoutSealed":true`), 1))
		}},
		{"ambiguous projection member", "invalid intake projection", func(in *intakeHandoffFiles) {
			in.projection = json.RawMessage(bytes.Replace(fixture.Projection, []byte(`"holdoutSealed":true`),
				[]byte(`"holdoutSealed":false,"HoldoutSealed":true`), 1))
		}},
		{"owner projection", "synthetic intake projection", func(in *intakeHandoffFiles) {
			in.projection.(map[string]any)["evidenceKind"] = "owner"
		}},
		{"unsealed split", "sealed holdout split", func(in *intakeHandoffFiles) {
			delete(in.projection.(map[string]any)["split"].(map[string]any), "holdoutSealed")
		}},
		{"missing reviewed policy", "missing reviewed policy", func(in *intakeHandoffFiles) {
			in.policies = in.policies[1:]
		}},
		{"duplicate reviewed policy", "duplicate reviewed policy", func(in *intakeHandoffFiles) {
			in.policies = append(in.policies, in.policies[0])
		}},
		{"unrelated reviewed policy", "outside the projection", func(in *intakeHandoffFiles) {
			unrelated := maps.Clone(in.policies[0])
			unrelated["episode"] = "unrelated-episode"
			in.policies = append(in.policies, unrelated)
		}},
		{"caller-supplied policy enrollment", "invalid reviewed policies", func(in *intakeHandoffFiles) {
			in.policies[0]["enrollment"] = in.holdoutEnrollment
		}},
		{"missing enrollment and policy", "missing projected policy enrollment", func(in *intakeHandoffFiles) {
			projection := in.projection.(map[string]any)
			projection["policyEnrollments"] = projection["policyEnrollments"].([]any)[1:]
			in.policies = in.policies[1:]
		}},
		{"changed enrollment reference", "does not match the pinned split", func(in *intakeHandoffFiles) {
			in.holdoutPin["enrollmentSHA256"] = strings.Repeat("0", 64)
		}},
		{"holdout split completion time", "holdout completion time", func(in *intakeHandoffFiles) {
			in.holdoutEpisode["completedAt"] = "2026-01-25T12:00:00Z"
		}},
		{"holdout split exclusions", "holdout exclusions", func(in *intakeHandoffFiles) {
			in.holdoutEpisode["exclusions"] = []string{"assertion failure observed after 87258ms"}
		}},
		{"holdout enrollment completion time", "completion time", func(in *intakeHandoffFiles) {
			in.holdoutEnrollment["completedAt"] = "2026-01-25T12:00:00Z"
		}},
		{"holdout enrollment report", "invalid intake projection", func(in *intakeHandoffFiles) {
			in.holdoutEnrollment["report"] = map[string]any{"finding": "newly exposed failure"}
		}},
		{"holdout enrollment paid runtimes", "invalid intake projection", func(in *intakeHandoffFiles) {
			in.holdoutEnrollment["runnerCosts"] = []int{87258, 87259}
		}},
		{"holdout archive", "holdout archive", func(in *intakeHandoffFiles) {
			projection := in.projection.(map[string]any)
			for _, row := range private.Episodes {
				if row.ID == in.holdoutEpisode["id"] {
					projection["archives"] = append(projection["archives"].([]any), row.Archive)
				}
			}
		}},
		{"holdout paid costs", "holdout paid costs", func(in *intakeHandoffFiles) {
			projection := in.projection.(map[string]any)
			for _, row := range private.Episodes {
				if row.ID == in.holdoutEpisode["id"] {
					projection["calibrationCosts"] = append(projection["calibrationCosts"].([]any), row.PaidCosts)
				}
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := mutableIntakeHandoff(t, fixture)
			test.change(&files)
			args, out := freezeIntakeArgs(t, files.projection, files.policies, map[string]any{})
			err := benchmark.Run(args, strings.NewReader(""), io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.diagnostic) {
				t.Fatalf("expected %q before scheduler validation, got %v", test.diagnostic, err)
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected handoff published an output: %v", err)
			}
		})
	}
}

type intakeHandoffFiles struct {
	projection        any
	policies          []map[string]any
	holdoutEpisode    map[string]any
	holdoutPin        map[string]any
	holdoutEnrollment map[string]any
}

func mutableIntakeHandoff(t *testing.T, fixture freezeIntakeFixture) intakeHandoffFiles {
	t.Helper()
	var projection map[string]any
	decoder := json.NewDecoder(bytes.NewReader(fixture.Projection))
	decoder.UseNumber()
	if err := decoder.Decode(&projection); err != nil {
		t.Fatal(err)
	}
	files := intakeHandoffFiles{projection: projection}
	for _, record := range fixture.Policies {
		files.policies = append(files.policies, maps.Clone(record))
	}
	for _, group := range projection["split"].(map[string]any)["groups"].([]any) {
		group := group.(map[string]any)
		if group["split"] == "holdout" {
			files.holdoutEpisode = group["episodes"].([]any)[0].(map[string]any)
			break
		}
	}
	for _, pin := range projection["policyEnrollments"].([]any) {
		pin := pin.(map[string]any)
		if pin["episode"] == files.holdoutEpisode["id"] {
			files.holdoutPin = pin
			files.holdoutEnrollment = pin["enrollment"].(map[string]any)
			return files
		}
	}
	t.Fatal("fixture is missing a pinned holdout episode")
	return intakeHandoffFiles{}
}
