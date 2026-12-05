package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	reviewedDecisionsRevision = "34c87e39e546a3d5a6718b17862bae36c4f33878"
	decisionDocumentLimit     = 16 << 20
)

type decisionReview struct {
	Policy            reviewedPolicy         `json:"policy"`
	ArgusEpisode      string                 `json:"argusEpisode"`
	SourcePullKey     string                 `json:"sourcePullKey"`
	ManifestSHA256    string                 `json:"manifestSHA256"`
	History           map[string]historyLink `json:"history"`
	CandidateIDs      map[string]string      `json:"candidateIds"`
	EnvironmentIDs    map[string]string      `json:"environmentIds"`
	AdditionalCheckMS map[string]*int64      `json:"additionalCheckMilliseconds"`
}

type decisionPolicyFiles struct {
	Review        string `json:"review"`
	Request       string `json:"request"`
	TrainingIndex string `json:"trainingIndex"`
	Constraints   string `json:"constraints"`
}

type decisionPolicyExecutable struct {
	path, sha256 string
}

func runDecisionPolicy(args []string) error {
	flags := flag.NewFlagSet("decision-policy", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	projectionPath := flags.String("projection", "", "synthetic sealed intake projection")
	var files decisionPolicyFiles
	flags.StringVar(&files.Review, "review", "", "reviewed policy and Argus crosswalk")
	flags.StringVar(&files.Request, "request", "", "unlabeled Argus target request")
	flags.StringVar(&files.TrainingIndex, "training-index", "", "Argus training index")
	flags.StringVar(&files.Constraints, "constraints", "", "reviewed Argus constraints")
	executable := flags.String("predictive-decisions", "", "absolute path to reviewed Argus binary")
	executableSHA := flags.String("executable-sha256", "", "reviewed local Argus binary digest")
	out := flags.String("out", "", "new output directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *projectionPath == "" || files.Review == "" || files.Request == "" || files.TrainingIndex == "" ||
		files.Constraints == "" || *out == "" || !filepath.IsAbs(*executable) || !sha256Text(*executableSHA) {
		return errors.New("usage: rv benchmark decision-policy --projection FILE --review FILE --request FILE --training-index FILE --constraints FILE --predictive-decisions ABSOLUTE_PATH --executable-sha256 SHA256 --out NEW_DIR")
	}
	target := filepath.Clean(*out)
	if err := validateBenchmarkOutputDirectory(target, "decision policy"); err != nil {
		return err
	}
	var projection freezeEvidence
	if err := readBenchmarkFile(*projectionPath, &projection); err != nil {
		return fmt.Errorf("invalid intake projection: %w", err)
	}
	review, err := readDecisionReview(files.Review)
	if err != nil {
		return err
	}
	_, err = publishDecisionPolicy(target, projection, review, files, decisionPolicyExecutable{path: *executable, sha256: *executableSHA})
	return err
}

func readDecisionReview(path string) (decisionReview, error) {
	var review decisionReview
	if err := readBenchmarkFile(path, &review); err != nil {
		return decisionReview{}, fmt.Errorf("invalid decision policy review: %w", err)
	}
	return review, nil
}

func publishDecisionPolicy(target string, projection freezeEvidence, review decisionReview, files decisionPolicyFiles,
	executable decisionPolicyExecutable,
) (json.RawMessage, error) {
	prepared, entry, controls, err := prepareDecisionTarget(projection, review.Policy)
	if err != nil {
		return nil, err
	}
	request, err := readDecisionFile(files.Request, decisionDocumentLimit)
	if err != nil {
		return nil, err
	}
	if err := verifyDecisionRequest(request, prepared, entry, review); err != nil {
		return nil, err
	}
	constraints, err := readDecisionFile(files.Constraints, decisionDocumentLimit)
	if err != nil {
		return nil, err
	}
	staged, err := os.MkdirTemp(filepath.Dir(target), ".decision-policy-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staged)
	trainingPath, index, err := stageDecisionTraining(files.TrainingIndex, filepath.Join(staged, "training"), entry, controls, review.History)
	if err != nil {
		return nil, err
	}
	stagedConstraints := filepath.Join(staged, "constraints.json")
	if err := os.WriteFile(stagedConstraints, constraints, 0600); err != nil {
		return nil, err
	}
	decision, err := runPinnedDecisions(executable.path, executable.sha256, request, trainingPath, stagedConstraints)
	if err != nil {
		return nil, err
	}
	policy, err := assembleDecisionPolicy(review, prepared, entry, controls, request, index, constraints, decision)
	if err != nil {
		return nil, err
	}
	policyBytes, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"request.json", request},
		{"decision.json", decision},
		{"policy.json", append(policyBytes, '\n')},
		{"predictive-decisions.sha256", []byte(executable.sha256 + "\n")},
	} {
		if err := os.WriteFile(filepath.Join(staged, file.name), file.data, 0600); err != nil {
			return nil, err
		}
	}
	if err := publishBenchmarkDirectory(staged, target, "decision policy"); err != nil {
		return nil, err
	}
	return policyBytes, nil
}

func prepareDecisionTarget(projection freezeEvidence, policy reviewedPolicy) (preparedEpisode, splitEpisode, map[string]reviewedControl, error) {
	expected, err := validateSyntheticProjection(projection)
	if err != nil {
		return preparedEpisode{}, splitEpisode{}, nil, err
	}
	if !sha256Text(expected[policy.Episode]) || policy.Model != nil {
		return preparedEpisode{}, splitEpisode{}, nil, errors.New("expected a scheduled episode and a reviewed policy without model evidence")
	}
	episodes, archives, err := calibrationInputs(projection.Split, projection.Archives)
	if err != nil {
		return preparedEpisode{}, splitEpisode{}, nil, err
	}
	entry := episodes[policy.Episode]
	var prepared preparedEpisode
	found := false
	for _, pin := range projection.PolicyEnrollments {
		if pin.Episode != policy.Episode {
			continue
		}
		if found || pin.EnrollmentSHA256 != entry.EnrollmentSHA256 {
			return preparedEpisode{}, splitEpisode{}, nil, errors.New("invalid or duplicate projected target enrollment")
		}
		prepared, err = preparePolicy(policyInput{Episode: pin.Episode, Enrollment: pin.Enrollment, policyFields: policy.policyFields}, entry)
		if err != nil {
			return preparedEpisode{}, splitEpisode{}, nil, err
		}
		found = true
	}
	if !found {
		return preparedEpisode{}, splitEpisode{}, nil, errors.New("missing projected target enrollment")
	}
	controls := make(map[string]reviewedControl, len(archives))
	for id, archived := range archives {
		controls[id] = reviewedControl{digest: episodes[id].ArchiveSHA256, enrollment: archived.enrollment}
	}
	return prepared, entry, controls, nil
}

func verifyDecisionRequest(request []byte, prepared preparedEpisode, entry splitEpisode, review decisionReview) error {
	var document struct {
		APIVersion string `json:"apiVersion"`
		Episodes   []struct {
			ID              string    `json:"id"`
			FeatureCutoffAt time.Time `json:"featureCutoffAt"`
			SourcePullKey   string    `json:"sourcePullKey"`
			Candidates      []struct {
				ID          string `json:"id"`
				Environment string `json:"environment"`
			} `json:"candidates"`
		} `json:"episodes"`
	}
	if err := json.Unmarshal(request, &document); err != nil {
		return fmt.Errorf("read Argus request: %w", err)
	}
	invalid := errors.New("Argus request does not match the reviewed target, candidate or environment mapping")
	if document.APIVersion != decisionRequestVersion || len(document.Episodes) != 1 ||
		!sha256Text(review.SourcePullKey) || !sha256Text(review.ManifestSHA256) {
		return invalid
	}
	target := document.Episodes[0]
	if target.ID != review.ArgusEpisode || target.SourcePullKey != review.SourcePullKey || !target.FeatureCutoffAt.Equal(entry.FeatureCutoff) ||
		len(target.Candidates) != len(prepared.checks) || len(review.CandidateIDs) != len(prepared.checks) {
		return invalid
	}
	candidates := make(map[string]string, len(target.Candidates))
	for _, row := range target.Candidates {
		if _, duplicate := candidates[row.ID]; duplicate || !sha256Text(row.ID) || row.Environment == "" {
			return invalid
		}
		candidates[row.ID] = row.Environment
	}
	for id, check := range prepared.checks {
		candidate := review.CandidateIDs[id]
		environment := review.EnvironmentIDs[check.Environment]
		if environment == "" || candidates[candidate] != environment {
			return invalid
		}
		delete(candidates, candidate)
	}
	return nil
}

func runPinnedDecisions(executable, digest string, request []byte, index, constraints string) ([]byte, error) {
	path, cleanup, err := pinBenchmarkExecutable(executable, digest, "predictive-decisions")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read predictive-decisions build provenance: %w", err)
	}
	settings := map[string]string{}
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	if info.Path != "github.com/stanimirivanov/argus/cmd/predictive-decisions" || info.GoVersion != "go1.26.11" ||
		settings["vcs.revision"] != reviewedDecisionsRevision || settings["vcs.modified"] != "false" {
		return nil, fmt.Errorf("predictive-decisions must be a clean Go 1.26.11 build from Argus %s", reviewedDecisionsRevision)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-training-index", index, "-constraints", constraints)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(request)
	stdout := boundedDecisionOutput{limit: decisionDocumentLimit}
	stderr := boundedDecisionOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("predictive-decisions: %w", ctx.Err())
		}
		return nil, fmt.Errorf("predictive-decisions failed: %w: %s", err, bytes.TrimSpace(stderr.buffer.Bytes()))
	}
	return stdout.buffer.Bytes(), nil
}

type boundedDecisionOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *boundedDecisionOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		return 0, errors.New("predictive-decisions output exceeds its byte limit")
	}
	return b.buffer.Write(p)
}

func assembleDecisionPolicy(review decisionReview, prepared preparedEpisode, entry splitEpisode, controls map[string]reviewedControl, request, index, constraints, decision []byte) (reviewedPolicy, error) {
	var response decisionEvidence
	if err := json.Unmarshal(decision, &response); err != nil {
		return reviewedPolicy{}, fmt.Errorf("read Argus response: %w", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, decision); err != nil {
		return reviewedPolicy{}, err
	}
	evidence := argusEvidence{
		Episode: review.ArgusEpisode, SHA256: decisionDigest(compact.Bytes()), ProducerRevision: reviewedDecisionsRevision,
		RequestVersion: decisionRequestVersion, RequestSHA256: decisionDigest(request), ConstraintsSHA256: decisionDigest(constraints),
		TrainingSHA256: decisionDigest(index), TrainingReplaySHA256: response.TrainingReplaySHA256, ManifestSHA256: review.ManifestSHA256,
		History: review.History, CandidateIDs: review.CandidateIDs, EnvironmentIDs: review.EnvironmentIDs,
		AdditionalCheckMS: review.AdditionalCheckMS, Decision: compact.Bytes(),
	}
	if _, _, err := readModelOrder(prepared, entry, evidence, controls, reviewedDecisionsRevision); err != nil {
		return reviewedPolicy{}, err
	}
	policy := review.Policy
	policy.Model = &modelInput{Status: "available", Evidence: &evidence}
	return policy, nil
}

func decisionDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func readDecisionFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readDecisionInput(file, limit)
}

func readDecisionInput(file *os.File, limit int64) ([]byte, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("expected a regular decision input within %d bytes: %s", limit, file.Name())
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("decision input exceeds %d bytes: %s", limit, file.Name())
	}
	return data, nil
}
