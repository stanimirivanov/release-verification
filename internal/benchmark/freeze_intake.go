package benchmark

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

type reviewedPolicy struct {
	Episode string `json:"episode"`
	policyFields
}

func runFreezeIntake(args []string) error {
	flags := flag.NewFlagSet("freeze-intake", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	projectionPath := flags.String("projection", "", "synthetic sealed intake projection")
	policyPath := flags.String("policies", "", "array of reviewed synthetic policies")
	schedulerPath := flags.String("scheduler", "", "pinned local Argus scheduler declaration")
	out := flags.String("out", "", "new output directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *projectionPath == "" || *policyPath == "" || *schedulerPath == "" || *out == "" {
		return errors.New("usage: rv benchmark freeze-intake --projection FILE --policies FILE --scheduler FILE --out NEW_DIR")
	}

	var projection freezeEvidence
	if err := readBenchmarkFile(*projectionPath, &projection); err != nil {
		return fmt.Errorf("invalid intake projection: %w", err)
	}
	var policies []reviewedPolicy
	if err := readBenchmarkFile(*policyPath, &policies); err != nil {
		return fmt.Errorf("invalid reviewed policies: %w", err)
	}
	var config schedulerConfig
	if err := readBenchmarkFile(*schedulerPath, &config); err != nil {
		return fmt.Errorf("invalid scheduler declaration: %w", err)
	}
	input, err := assembleIntakeFreeze(projection, policies, config)
	if err != nil {
		return err
	}

	target := filepath.Clean(*out)
	if err := validateBenchmarkOutputDirectory(target, "freeze"); err != nil {
		return err
	}
	var result bytes.Buffer
	if err := writeFreeze(input, &result); err != nil {
		return err
	}
	return publishIntakeFreeze(target, result.Bytes())
}

func assembleIntakeFreeze(projection freezeEvidence, policies []reviewedPolicy, config schedulerConfig) (freezeInput, error) {
	expected, err := validateSyntheticProjection(projection)
	if err != nil {
		return freezeInput{}, err
	}
	byEpisode := make(map[string]reviewedPolicy, len(policies))
	for _, policy := range policies {
		if _, exists := byEpisode[policy.Episode]; exists {
			return freezeInput{}, fmt.Errorf("duplicate reviewed policy for %q", policy.Episode)
		}
		byEpisode[policy.Episode] = policy
	}
	input := freezeInput{Split: projection.Split, Archives: projection.Archives,
		Calibration: projection.CalibrationCosts, Scheduler: config}
	for _, pin := range projection.PolicyEnrollments {
		digest, exists := expected[pin.Episode]
		if !exists {
			return freezeInput{}, fmt.Errorf("unexpected or duplicate projected policy enrollment for %q", pin.Episode)
		}
		if !sha256Text(digest) || digest != pin.EnrollmentSHA256 {
			return freezeInput{}, fmt.Errorf("projected enrollment for %q does not match the pinned split", pin.Episode)
		}
		if pin.Enrollment.CompletedAt != nil {
			return freezeInput{}, fmt.Errorf("completion time must be sealed in projected policy enrollment %q", pin.Episode)
		}
		delete(expected, pin.Episode)
		policy, ok := byEpisode[pin.Episode]
		if !ok {
			return freezeInput{}, fmt.Errorf("missing reviewed policy for %q", pin.Episode)
		}
		delete(byEpisode, pin.Episode)
		input.Policies = append(input.Policies, policyInput{Episode: pin.Episode, Enrollment: pin.Enrollment, policyFields: policy.policyFields})
	}
	if len(expected) != 0 {
		return freezeInput{}, errors.New("missing projected policy enrollment for a calibration or holdout episode")
	}
	if len(byEpisode) != 0 {
		return freezeInput{}, errors.New("reviewed policies include episodes outside the projection")
	}
	return input, nil
}

func validateSyntheticProjection(projection freezeEvidence) (map[string]string, error) {
	if projection.EvidenceKind != "synthetic" {
		return nil, errors.New("expected a synthetic intake projection")
	}
	if !projection.Split.HoldoutSealed {
		return nil, errors.New("expected a sealed holdout split")
	}
	expected := map[string]string{}
	holdouts := map[string]bool{}
	for _, group := range projection.Split.Groups {
		if group.Split != "calibration" && group.Split != "holdout" {
			continue
		}
		for _, episode := range group.Episodes {
			if group.Split == "holdout" {
				holdouts[episode.ID] = true
				if episode.CompletedAt != nil {
					return nil, fmt.Errorf("holdout completion time must be sealed for %q", episode.ID)
				}
				if len(episode.Exclusions) != 0 {
					return nil, fmt.Errorf("holdout exclusions must be empty for %q", episode.ID)
				}
				if !sha256Text(episode.ArchiveSHA256) {
					return nil, fmt.Errorf("expected a pinned holdout archive digest for %q", episode.ID)
				}
			}
			expected[episode.ID] = episode.EnrollmentSHA256
		}
	}
	for _, archived := range projection.Archives {
		if id := episodeID(archived); holdouts[id] {
			return nil, fmt.Errorf("holdout archive %q must be kept sealed during freeze", id)
		}
	}
	for _, costs := range projection.CalibrationCosts {
		if holdouts[costs.Episode] {
			return nil, fmt.Errorf("holdout paid costs for %q must be kept sealed during freeze", costs.Episode)
		}
	}
	return expected, nil
}

func validateBenchmarkOutputDirectory(path, kind string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("publishing an intake %s requires Linux", kind)
	}
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("inspect %s output parent: %w", kind, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a %s output parent directory at %q: %w", kind, parent, os.ErrInvalid)
	}
	_, err = os.Lstat(path)
	if err == nil {
		return &os.PathError{Op: "prepare " + kind + " output", Path: path, Err: os.ErrExist}
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect %s output: %w", kind, err)
	}
	return nil
}

func publishIntakeFreeze(path string, result []byte) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".freeze-intake-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	digest := fmt.Sprintf("%x\n", sha256.Sum256(bytes.TrimSuffix(result, []byte("\n"))))
	if err := os.WriteFile(filepath.Join(dir, "freeze.json"), result, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "freeze.sha256"), []byte(digest), 0600); err != nil {
		return err
	}
	return publishBenchmarkDirectory(dir, path, "freeze")
}
