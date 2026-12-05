package benchmark_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stanimirivanov/release-verification/internal/benchmark"
)

func TestBenchmarkBuildsSyntheticArgusDecisionPolicy(t *testing.T) {
	binary := decisionFixtureBinary(t)
	fixture := newDecisionPolicyFixture(t, binary)
	if err := benchmark.Run(fixture.args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	policy := readFixtureFile(t, filepath.Join(fixture.out, "policy.json"))
	gotRequest := readFixtureFile(t, filepath.Join(fixture.out, "request.json"))
	response := readFixtureFile(t, filepath.Join(fixture.out, "decision.json"))
	if !bytes.Equal(gotRequest, readFixtureFile(t, fixture.request)) {
		t.Fatal("the command did not retain the exact Argus request")
	}
	direct := exec.Command(binary, "-training-index", filepath.Join(fixture.out, "training", "training.json"),
		"-constraints", filepath.Join(fixture.out, "constraints.json"))
	direct.Stdin = bytes.NewReader(gotRequest)
	original, err := direct.Output()
	if err != nil || !bytes.Equal(response, original) {
		t.Fatalf("the retained response differs from direct native Argus execution: %v", err)
	}
	var reviewed struct {
		Episode string
		Model   struct {
			Status   string
			Evidence struct {
				ProducerRevision, RequestSHA256, SHA256 string
				Decision                                json.RawMessage
				History                                 map[string]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(policy, &reviewed); err != nil {
		t.Fatal(err)
	}
	evidence := reviewed.Model.Evidence
	if reviewed.Episode != fixture.target.ID || reviewed.Model.Status != "available" ||
		evidence.ProducerRevision != reviewedSchedulerRevision || evidence.RequestSHA256 != fixtureDigest(string(gotRequest)) ||
		evidence.SHA256 != fixtureDigest(strings.TrimSuffix(string(response), "\n")) ||
		!bytes.Equal(evidence.Decision, bytes.TrimSuffix(response, []byte("\n"))) || len(evidence.History) != len(fixture.target.History) {
		t.Fatalf("generated freeze policy does not pin the original Argus decision and reviewed history: %+v", reviewed)
	}

	schedulerBinary := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if schedulerBinary == "" {
		t.Fatal("set RV_ARGUS_ORDERED_SCHEDULE to the reviewed local scheduler for this fixture")
	}
	var policies []json.RawMessage
	for _, row := range fixture.intake.Policies {
		if row["episode"] == fixture.target.ID {
			policies = append(policies, policy)
		} else {
			policies = append(policies, decisionFixtureJSON(t, row))
		}
	}
	scheduler := map[string]any{"executable": schedulerBinary, "sha256": fixtureDigest(string(readFixtureFile(t, schedulerBinary))),
		"producerRevision": reviewedSchedulerRevision, "timeoutMilliseconds": 2000,
		"requestVersion": "argus.dev/predictive-ordered-schedule-request/v1", "responseVersion": "argus.dev/predictive-ordered-schedule/v1"}
	args, frozenDir := freezeIntakeArgs(t, fixture.intake.Projection, policies, scheduler)
	if err := benchmark.Run(args, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	frozen := readFixtureFile(t, filepath.Join(frozenDir, "freeze.json"))
	if !bytes.Contains(frozen, []byte(`"fallback":"full-control:argus-abstention"`)) {
		t.Fatal("native freeze did not keep the real Argus abstention decision")
	}
	var scorecard bytes.Buffer
	input := map[string]any{"freeze": json.RawMessage(frozen),
		"freezeSHA256": strings.TrimSpace(string(readFixtureFile(t, filepath.Join(frozenDir, "freeze.sha256")))),
		"split":        fixture.split, "archives": fixture.archives, "costs": fixture.costs,
		"independentPairs": []map[string]string{{"pair": intakePerfeng + " → " + intakeArgus, "source": intakeReference},
			{"pair": intakeMicrocks + " → " + intakeRV, "source": intakeReference}}}
	if err := benchmark.Run(offlineScorecardArgs(t, input), strings.NewReader(""), &scorecard); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(scorecard.Bytes(), directScorecard(t, input)) ||
		!bytes.Contains(scorecard.Bytes(), []byte(`"completeHoldoutGroups":2`)) {
		t.Fatal("the resulting synthetic freeze did not score both holdout groups through native replay")
	}
}

func TestBenchmarkRejectsLateArgusDecisionHistory(t *testing.T) {
	binary := decisionFixtureBinary(t)
	for _, delay := range []time.Duration{0, time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			fixture := newDecisionPolicyFixture(t, binary)
			path := filepath.Join(fixture.dir, "training-1.json")
			var envelope struct {
				Observation json.RawMessage `json:"observation"`
				SHA256      string          `json:"sha256"`
			}
			if err := json.Unmarshal(readFixtureFile(t, path), &envelope); err != nil {
				t.Fatal(err)
			}
			var coordinates struct{ ControlCompletedAt time.Time }
			if err := json.Unmarshal(envelope.Observation, &coordinates); err != nil {
				t.Fatal(err)
			}
			late := fixture.target.FeatureCutoff.Add(delay).Format(time.RFC3339)
			envelope.Observation = bytes.ReplaceAll(envelope.Observation, []byte(coordinates.ControlCompletedAt.Format(time.RFC3339)), []byte(late))
			newDigest := fixtureDigest(string(envelope.Observation))
			link := fixture.review["history"].(map[string]any)["training-1"].(map[string]any)
			pins := link["observations"].(map[string]string)
			link["observations"] = map[string]string{newDigest: pins[envelope.SHA256]}
			envelope.SHA256 = newDigest
			writeJSON(t, path, envelope)
			writeJSON(t, fixture.reviewPath, fixture.review)
			rejectDecisionFixture(t, fixture, "outside the reviewed pre-cutoff control window")
		})
	}
}

func TestBenchmarkRejectsMismatchedArgusDecisionPolicy(t *testing.T) {
	binary := decisionFixtureBinary(t)
	for _, test := range []struct {
		name, reason string
		change       func(map[string]any)
	}{
		{"candidate", "does not match the reviewed target, candidate or environment mapping", func(review map[string]any) {
			for id := range review["candidateIds"].(map[string]string) {
				review["candidateIds"].(map[string]string)[id] = fixtureDigest("unrelated candidate")
			}
		}},
		{"manifest", "does not match the reviewed episode, history, candidates or costs", func(review map[string]any) {
			review["manifestSHA256"] = fixtureDigest("unrelated manifest")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newDecisionPolicyFixture(t, binary)
			test.change(fixture.review)
			writeJSON(t, fixture.reviewPath, fixture.review)
			rejectDecisionFixture(t, fixture, test.reason)
		})
	}
}

func TestBenchmarkRejectsUnsealedArgusDecisionInputs(t *testing.T) {
	binary := decisionFixtureBinary(t)
	fixture := newDecisionPolicyFixture(t, binary)
	projectionPath := fixture.args[slices.Index(fixture.args, "--projection")+1]
	var projection map[string]json.RawMessage
	if err := json.Unmarshal(readFixtureFile(t, projectionPath), &projection); err != nil {
		t.Fatal(err)
	}
	var archives []json.RawMessage
	if err := json.Unmarshal(projection["archives"], &archives); err != nil {
		t.Fatal(err)
	}
	projection["archives"] = decisionFixtureJSON(t, append(archives, fixture.archives[0]))
	writeJSON(t, projectionPath, projection)
	rejectDecisionFixture(t, fixture, "must be kept sealed during freeze")
}

func TestBenchmarkRejectsUnpinnedArgusDecisions(t *testing.T) {
	binary := decisionFixtureBinary(t)
	fixture := newDecisionPolicyFixture(t, binary)
	fixture.args[slices.Index(fixture.args, "--executable-sha256")+1] = fixtureDigest("unrelated executable")
	rejectDecisionFixture(t, fixture, "binary does not match pinned SHA-256")
}

func decisionFixtureBinary(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("publishing decision policy requires Linux")
	}
	binary := os.Getenv("RV_ARGUS_PREDICTIVE_DECISIONS")
	if binary == "" {
		t.Skip("set RV_ARGUS_PREDICTIVE_DECISIONS to the reviewed local binary")
	}
	return binary
}

func rejectDecisionFixture(t *testing.T, fixture decisionPolicyFixture, reason string) {
	t.Helper()
	if err := benchmark.Run(fixture.args, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("wanted %q, got %v", reason, err)
	}
	if _, err := os.Stat(fixture.out); !os.IsNotExist(err) {
		t.Fatalf("rejected decision created a result directory: %v", err)
	}
}

type decisionEpisodeFixture struct {
	ID, ArchiveSHA256 string
	FeatureCutoff     time.Time
	History           []string
}

type decisionPolicyFixture struct {
	intake          freezeIntakeFixture
	target          decisionEpisodeFixture
	split           json.RawMessage
	archives, costs []json.RawMessage
	args            []string
	request, out    string
	review          map[string]any
	reviewPath      string
	dir             string
}

func newDecisionPolicyFixture(t *testing.T, binary string) decisionPolicyFixture {
	t.Helper()
	fixture := decisionPolicyFixture{intake: makeFreezeIntakeFixture(t)}
	type retainedEpisode struct {
		ID                 string
		Archive, PaidCosts json.RawMessage
	}
	var result struct {
		Split    json.RawMessage
		Episodes []retainedEpisode
	}
	if err := json.Unmarshal(fixture.intake.Private, &result); err != nil {
		t.Fatal(err)
	}
	fixture.split = result.Split
	var split struct {
		Groups []struct {
			Split    string
			Episodes []decisionEpisodeFixture
		}
	}
	if err := json.Unmarshal(result.Split, &split); err != nil {
		t.Fatal(err)
	}
	byID := map[string]retainedEpisode{}
	all := map[string]decisionEpisodeFixture{}
	for _, row := range result.Episodes {
		byID[row.ID] = row
	}
	for _, group := range split.Groups {
		for _, row := range group.Episodes {
			all[row.ID] = row
			if group.Split != "holdout" {
				continue
			}
			if fixture.target.ID == "" {
				fixture.target = row
			}
			fixture.archives = append(fixture.archives, byID[row.ID].Archive)
			fixture.costs = append(fixture.costs, byID[row.ID].PaidCosts)
		}
	}
	if fixture.target.ID == "" || len(fixture.target.History) == 0 {
		t.Fatal("expected a holdout with projected history")
	}
	return writeDecisionPolicyFixture(t, fixture, binary, fixtureControlIdentity(t, byID[fixture.target.ID].Archive),
		func(id string) (fixtureControl, decisionEpisodeFixture) {
			return fixtureControlIdentity(t, byID[id].Archive), all[id]
		})
}

func writeDecisionPolicyFixture(t *testing.T, fixture decisionPolicyFixture, binary string, target fixtureControl,
	priorControl func(string) (fixtureControl, decisionEpisodeFixture),
) decisionPolicyFixture {
	t.Helper()
	var policy map[string]any
	for _, row := range fixture.intake.Policies {
		if row["episode"] == fixture.target.ID {
			policy = row
			break
		}
	}
	identity := target.Eligible[0].RegistrationIdentity
	argusTarget := "decision-target"
	manifest := fixtureDigest("reviewed synthetic target manifest")
	candidate := fixtureDigest(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests","Family":"functional-api","Adapter":"playwright","Project":null,"Environment":null,"SuiteKey":"api","TestKey":"orders"}`)
	providerID := strings.Split(target.Snapshot.Provider, "/")[1]
	sourcePull := fixtureDigest(fmt.Sprintf(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":%q,"Number":%d}`, providerID, target.PullRequest.Number))
	dir := t.TempDir()
	fixture.dir = dir
	fixture.out, fixture.request = filepath.Join(dir, "result"), filepath.Join(dir, "request.json")
	projection, constraints := filepath.Join(dir, "projection.json"), filepath.Join(dir, "constraints.json")
	fixture.reviewPath = filepath.Join(dir, "review.json")
	training := filepath.Join(dir, "training.json")
	writeJSON(t, projection, fixture.intake.Projection)
	writeJSON(t, fixture.request, map[string]any{"apiVersion": "argus.dev/predictive-decisions-request/v1", "episodes": []map[string]any{{
		"id": argusTarget, "featureCutoffAt": fixture.target.FeatureCutoff, "sourcePullKey": sourcePull,
		"candidates": []map[string]string{{"id": candidate, "repositoryKey": fixtureDigest(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests"}`),
			"family": "functional-api", "environment": "ci", "decision": "RUN_REQUIRED"}},
	}}})
	writeJSON(t, constraints, map[string]any{"apiVersion": "argus.dev/predictive-stage-constraints/v1", "episodes": []map[string]any{{
		"id": argusTarget, "reviewId": "synthetic-review", "reviewedBy": "fixture-owner", "reviewedAt": fixture.target.FeatureCutoff.Add(-time.Minute),
		"featureCutoffAt": fixture.target.FeatureCutoff, "manifestSha256": manifest,
		"environments": []map[string]any{{"key": "ci", "capacityUnits": 1, "setupDurationMs": 10}},
		"tests":        []map[string]any{{"id": candidate, "environment": "ci", "resourceUnits": 1, "coldStartDurationMs": 60, "dependencies": []string{}}},
	}}})
	history := map[string]any{}
	index := make([]map[string]any, 0, len(fixture.target.History))
	for i, id := range fixture.target.History {
		control, episode := priorControl(id)
		name := fmt.Sprintf("training-%d", i+1)
		obs, digest := fixtureArgusObservation(t, control, episode.FeatureCutoff, name)
		writeJSON(t, filepath.Join(dir, name+".json"), obs)
		index = append(index, map[string]any{"id": name, "observations": []string{name + ".json"}})
		history[name] = map[string]any{"episode": id, "archiveSHA256": episode.ArchiveSHA256, "observations": map[string]string{
			digest: fixtureDigest(`{"Provider":"github","Host":"github.com","ProviderRepositoryID":"fixture-tests","Adapter":"playwright","Project":null,"Environment":null}`),
		}}
	}
	writeJSON(t, training, map[string]any{"apiVersion": "argus.dev/predictive-dataset-index/v1", "holdoutStart": fixture.target.FeatureCutoff,
		"holdoutEnd": fixture.target.FeatureCutoff.Add(time.Hour), "episodes": index})
	fixture.review = map[string]any{"policy": policy, "argusEpisode": argusTarget, "sourcePullKey": sourcePull, "manifestSHA256": manifest,
		"history": history, "candidateIds": map[string]string{identity: candidate}, "environmentIds": map[string]string{"fixture-env": "ci"},
		"additionalCheckMilliseconds": map[string]int{identity: 40}}
	writeJSON(t, fixture.reviewPath, fixture.review)
	fixture.args = []string{"decision-policy", "--projection", projection, "--review", fixture.reviewPath, "--request", fixture.request,
		"--training-index", training, "--constraints", constraints, "--predictive-decisions", binary,
		"--executable-sha256", fixtureDigest(string(readFixtureFile(t, binary))), "--out", fixture.out}
	return fixture
}

type fixtureControl struct {
	PullRequest struct {
		Number int
		Head   string
	}
	Base     string
	Snapshot struct{ Provider string }
	Eligible []struct{ RegistrationIdentity string }
}

func fixtureControlIdentity(t *testing.T, archive json.RawMessage) fixtureControl {
	t.Helper()
	var identity fixtureControl
	if err := json.Unmarshal(archive, &identity); err != nil {
		t.Fatal(err)
	}
	return identity
}

type fixtureArgusTest struct {
	SuiteKey     string   `json:"suiteKey"`
	TestKey      string   `json:"testKey"`
	Decision     string   `json:"decision"`
	Reasons      []string `json:"reasons"`
	Capabilities []string `json:"capabilities"`
	MappingKeys  []string `json:"mappingKeys"`
	Outcome      string   `json:"outcome"`
	DurationMS   int      `json:"durationMs"`
}

func fixtureArgusObservation(t *testing.T, control fixtureControl, cutoff time.Time, name string) (map[string]any, string) {
	t.Helper()
	return fixtureArgusObservationWithTests(t, control, cutoff, name, []fixtureArgusTest{{
		SuiteKey: "api", TestKey: "orders", Decision: "RUN_REQUIRED", Reasons: []string{"DIRECT_CAPABILITY_IMPACT"},
		Capabilities: []string{"orders"}, MappingKeys: []string{}, Outcome: "failed", DurationMS: 60,
	}})
}

func fixtureArgusObservationWithTests(t *testing.T, control fixtureControl, cutoff time.Time, name string, tests []fixtureArgusTest) (map[string]any, string) {
	t.Helper()
	owner, repo, _ := strings.Cut(control.Snapshot.Provider, "/")
	var payload bytes.Buffer
	// The observation envelope hashes the owner's canonical struct field order.
	raw := fmt.Sprintf(`{
  "apiVersion":"argus.dev/predictive-observation/v1",
  "change":{
    "sourceRepository":{"provider":"github","host":"github.com","providerRepositoryId":%q,"owner":%q,"name":%q},
    "pullRequest":{"number":%d},"baseRevision":{"algorithm":"git-sha256","digest":%q},"headRevision":{"algorithm":"git-sha1","digest":%q},
    "observedAt":%q,"trigger":{"provider":"github","deliveryId":%q,"event":"pull_request","action":"synchronize"}},
  "files":[{"path":"api/openapi.yaml","kind":"modified","additions":1,"deletions":0,"patchStatus":"complete"}],"filesTruncated":false,
  "manifest":{"apiVersion":"argus.dev/execution-manifest/v1","sha256":%q},"featureCutoffAt":%q,"family":"functional-api",
  "testRepository":{"provider":"github","host":"github.com","providerRepositoryId":"fixture-tests","owner":"fixture","name":"tests"},
  "testRevision":{"algorithm":"git-sha1","digest":%q},"adapter":"playwright","project":null,"environment":null,"controlAttemptId":%q,
  "controlStartedAt":%q,"controlCompletedAt":%q,
  "tests":%s}`, repo, owner, repo, control.PullRequest.Number,
		control.Base, control.PullRequest.Head, cutoff.Format(time.RFC3339), name, fixtureDigest("synthetic training manifest"),
		cutoff.Format(time.RFC3339), strings.Repeat("d", 40), name, cutoff.Add(time.Second).Format(time.RFC3339), cutoff.Add(2*time.Second).Format(time.RFC3339),
		decisionFixtureJSON(t, tests))
	if err := json.Compact(&payload, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	digest := fixtureDigest(payload.String())
	return map[string]any{"observation": json.RawMessage(payload.Bytes()), "sha256": digest}, digest
}

func decisionFixtureJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readFixtureFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
