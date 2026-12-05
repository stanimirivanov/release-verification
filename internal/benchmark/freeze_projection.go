package benchmark

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
)

func runExtractFreezeProjection(in io.Reader, out io.Writer) error {
	var result struct {
		intakeResult
		Projection json.RawMessage `json:"freezeEvidence"`
	}
	if err := decodeBenchmarkFile(in, &result); err != nil {
		return fmt.Errorf("read intake result: %w", err)
	}
	if result.Version != 1 || result.EvidenceKind != "synthetic" {
		return errors.New("expected a versioned synthetic intake result")
	}
	if len(result.Projection) == 0 || result.Projection[0] != '{' {
		return errors.New("expected a freeze evidence object in the intake result")
	}
	var projection freezeEvidence
	if err := decodeBenchmarkFile(bytes.NewReader(result.Projection), &projection); err != nil {
		return fmt.Errorf("invalid freeze projection: %w", err)
	}
	expected, err := validateSyntheticProjection(projection)
	if err != nil {
		return err
	}
	original, err := jsonDigest(result.Split)
	if err != nil {
		return err
	}
	projected, err := jsonDigest(projection.Split)
	if err != nil {
		return err
	}
	if !result.Split.HoldoutSealed || original != projected {
		return errors.New("freeze projection split does not match the original sealed intake split")
	}
	index, _, err := calibrationInputs(projection.Split, projection.Archives)
	if err != nil {
		return err
	}
	if err := validateProjectionEnrollments(projection.PolicyEnrollments, expected); err != nil {
		return err
	}
	if err := validateProjectionCalibrationCosts(projection.CalibrationCosts, result.Episodes, index); err != nil {
		return err
	}

	// Emit the original object so opaque runner output retains its number tokens.
	_, err = out.Write(append(result.Projection, '\n'))
	return err
}

func validateProjectionEnrollments(enrollments []policyEnrollment, expected map[string]string) error {
	for _, pin := range enrollments {
		digest := expected[pin.Episode]
		if !sha256Text(digest) || digest != pin.EnrollmentSHA256 {
			return fmt.Errorf("projected enrollment for %q does not match the pinned split", pin.Episode)
		}
		if pin.Enrollment.CompletedAt != nil {
			return fmt.Errorf("completion time must be sealed in projected policy enrollment %q", pin.Episode)
		}
		actual, err := enrollmentDigest(pin.Enrollment)
		if err != nil {
			return err
		}
		if actual != digest {
			return fmt.Errorf("projected enrollment for %q does not match the pinned split", pin.Episode)
		}
		delete(expected, pin.Episode)
	}
	if len(expected) != 0 {
		return errors.New("missing projected policy enrollment for a calibration or holdout episode")
	}
	return nil
}

func validateProjectionCalibrationCosts(costs []observedCosts, rows []intakeEpisode, index map[string]splitEpisode) error {
	retained := map[string]*observedCosts{}
	for id, episode := range index {
		if episode.split == "calibration" {
			retained[id] = nil
		}
	}
	for _, row := range rows {
		prior, calibration := retained[row.ID]
		if !calibration {
			continue
		}
		if prior != nil || row.PaidCosts == nil {
			return fmt.Errorf("expected one retained calibration cost report for %q", row.ID)
		}
		retained[row.ID] = row.PaidCosts
	}
	for _, cost := range costs {
		if !reflect.DeepEqual(retained[cost.Episode], &cost) {
			return fmt.Errorf("calibration costs do not match the retained intake for %q", cost.Episode)
		}
		delete(retained, cost.Episode)
	}
	if len(retained) != 0 {
		return errors.New("missing projected calibration costs")
	}
	return nil
}
