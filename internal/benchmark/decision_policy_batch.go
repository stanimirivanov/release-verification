package benchmark

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

type decisionBatchInput struct {
	review decisionReview
	files  decisionPolicyFiles
}

func runDecisionPolicyBatch(args []string) error {
	flags := flag.NewFlagSet("decision-policy-batch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	projectionPath := flags.String("projection", "", "synthetic sealed intake projection")
	manifestPath := flags.String("manifest", "", "reviewed decision input file paths for each scheduled episode")
	executablePath := flags.String("predictive-decisions", "", "absolute path to reviewed Argus binary")
	executableSHA := flags.String("executable-sha256", "", "reviewed local Argus binary digest")
	out := flags.String("out", "", "new output directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *projectionPath == "" || *manifestPath == "" || *out == "" ||
		!filepath.IsAbs(*executablePath) || !sha256Text(*executableSHA) {
		return errors.New("usage: rv benchmark decision-policy-batch --projection FILE --manifest FILE --predictive-decisions ABSOLUTE_PATH --executable-sha256 SHA256 --out NEW_DIR")
	}
	target := filepath.Clean(*out)
	if err := validateBenchmarkOutputDirectory(target, "decision policy batch"); err != nil {
		return err
	}
	var projection freezeEvidence
	if err := readBenchmarkFile(*projectionPath, &projection); err != nil {
		return fmt.Errorf("invalid intake projection: %w", err)
	}
	inputs, err := readDecisionBatchInputs(*manifestPath, projection)
	if err != nil {
		return err
	}
	staged, err := os.MkdirTemp(filepath.Dir(target), ".decision-policy-batch-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	episodes := filepath.Join(staged, "episodes")
	if err := os.Mkdir(episodes, 0700); err != nil {
		return err
	}
	policies := make([]json.RawMessage, 0, len(inputs))
	executable := decisionPolicyExecutable{path: *executablePath, sha256: *executableSHA}
	for i, input := range inputs {
		policy, err := publishDecisionPolicy(filepath.Join(episodes, strconv.Itoa(i+1)), projection, input.review, input.files, executable)
		if err != nil {
			return fmt.Errorf("prepare decision policy for episode %q: %w", input.review.Policy.Episode, err)
		}
		policies = append(policies, policy)
	}
	policyBytes, err := json.Marshal(policies)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staged, "policies.json"), append(policyBytes, '\n'), 0600); err != nil {
		return err
	}
	return publishBenchmarkDirectory(staged, target, "decision policy batch")
}

func readDecisionBatchInputs(path string, projection freezeEvidence) ([]decisionBatchInput, error) {
	expected, err := validateSyntheticProjection(projection)
	if err != nil {
		return nil, err
	}
	if len(expected) == 0 {
		return nil, errors.New("expected a scheduled calibration or holdout episode")
	}
	var manifest []decisionPolicyFiles
	if err := readBenchmarkFile(path, &manifest); err != nil {
		return nil, fmt.Errorf("invalid decision policy batch manifest: %w", err)
	}
	if manifest == nil {
		return nil, errors.New("expected a decision policy batch manifest array")
	}
	byEpisode := make(map[string]decisionBatchInput, len(manifest))
	for i, files := range manifest {
		for _, input := range []*string{&files.Review, &files.Request, &files.TrainingIndex, &files.Constraints} {
			if *input == "" {
				return nil, fmt.Errorf("decision policy manifest entry %d must name review, request, trainingIndex and constraints files", i+1)
			}
			if !filepath.IsAbs(*input) {
				*input = filepath.Join(filepath.Dir(path), *input)
			}
		}
		review, err := readDecisionReview(files.Review)
		if err != nil {
			return nil, fmt.Errorf("decision policy manifest entry %d: %w", i+1, err)
		}
		episode := review.Policy.Episode
		if _, ok := expected[episode]; !ok {
			return nil, fmt.Errorf("decision policy inputs name an unrelated episode %q", episode)
		}
		if _, duplicate := byEpisode[episode]; duplicate {
			return nil, fmt.Errorf("decision policy inputs duplicate episode %q", episode)
		}
		byEpisode[episode] = decisionBatchInput{review: review, files: files}
	}

	ordered := make([]decisionBatchInput, 0, len(expected))
	for _, pin := range projection.PolicyEnrollments {
		if _, ok := expected[pin.Episode]; !ok {
			return nil, fmt.Errorf("unexpected or duplicate projected policy enrollment for %q", pin.Episode)
		}
		delete(expected, pin.Episode)
		input, ok := byEpisode[pin.Episode]
		if !ok {
			return nil, fmt.Errorf("missing decision policy inputs for episode %q", pin.Episode)
		}
		ordered = append(ordered, input)
	}
	if len(expected) != 0 {
		return nil, errors.New("missing projected policy enrollment for a calibration or holdout episode")
	}
	return ordered, nil
}
