package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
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
	if err := readFreezeIntakeFile(*projectionPath, &projection); err != nil {
		return fmt.Errorf("invalid intake projection: %w", err)
	}
	var policies []reviewedPolicy
	if err := readFreezeIntakeFile(*policyPath, &policies); err != nil {
		return fmt.Errorf("invalid reviewed policies: %w", err)
	}
	var config schedulerConfig
	if err := readFreezeIntakeFile(*schedulerPath, &config); err != nil {
		return fmt.Errorf("invalid scheduler declaration: %w", err)
	}
	input, err := assembleIntakeFreeze(projection, policies, config)
	if err != nil {
		return err
	}

	target := filepath.Clean(*out)
	if err := validateIntakeFreezeDestination(target); err != nil {
		return err
	}
	var result bytes.Buffer
	if err := writeFreeze(input, &result); err != nil {
		return err
	}
	return publishIntakeFreeze(target, result.Bytes())
}

func readFreezeIntakeFile(path string, value any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	// Native archive digests include the original number tokens of opaque runner outputs.
	numbers := jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(func(data []byte, target *any) error {
		return decode(bytes.NewReader(data), target)
	}))
	return jsonv2.UnmarshalRead(file, value, json.DefaultOptionsV1(), jsonv2.RejectUnknownMembers(true),
		jsonv2.MatchCaseInsensitiveNames(false), jsontext.AllowDuplicateNames(false), numbers)
}

func assembleIntakeFreeze(projection freezeEvidence, policies []reviewedPolicy, config schedulerConfig) (freezeInput, error) {
	if projection.EvidenceKind != "synthetic" {
		return freezeInput{}, errors.New("expected a synthetic intake projection")
	}
	if !projection.Split.HoldoutSealed {
		return freezeInput{}, errors.New("expected a sealed holdout split")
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
					return freezeInput{}, fmt.Errorf("holdout completion time must be sealed for %q", episode.ID)
				}
				if len(episode.Exclusions) != 0 {
					return freezeInput{}, fmt.Errorf("holdout exclusions must be empty for %q", episode.ID)
				}
				if !sha256Text(episode.ArchiveSHA256) {
					return freezeInput{}, fmt.Errorf("expected a pinned holdout archive digest for %q", episode.ID)
				}
			}
			expected[episode.ID] = episode.EnrollmentSHA256
		}
	}
	for _, archived := range projection.Archives {
		if id := episodeID(archived); holdouts[id] {
			return freezeInput{}, fmt.Errorf("holdout archive %q must be kept sealed during freeze", id)
		}
	}
	for _, costs := range projection.CalibrationCosts {
		if holdouts[costs.Episode] {
			return freezeInput{}, fmt.Errorf("holdout paid costs for %q must be kept sealed during freeze", costs.Episode)
		}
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

func validateIntakeFreezeDestination(path string) error {
	if runtime.GOOS != "linux" {
		return errors.New("publishing an intake freeze requires Linux")
	}
	parent := filepath.Dir(path)
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("inspect freeze output parent: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a freeze output parent directory at %q: %w", parent, os.ErrInvalid)
	}
	_, err = os.Lstat(path)
	if err == nil {
		return &os.PathError{Op: "prepare freeze output", Path: path, Err: os.ErrExist}
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect freeze output: %w", err)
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
	return publishFreezeDirectory(dir, path)
}
