package benchmark

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type holdoutEvidence struct {
	archives []archive
	costs    []observedCosts
	pairs    []reviewedPair
}

func runExtractHoldout(args []string) error {
	const usage = "usage: rv benchmark extract-holdout --freeze FILE --freeze-sha256 FILE --split FILE --intake FILE --out NEW_DIR"
	flags := flag.NewFlagSet("extract-holdout", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	freezePath := flags.String("freeze", "", "retained freeze artifact")
	digestPath := flags.String("freeze-sha256", "", "separately retained freeze SHA-256 file")
	splitPath := flags.String("split", "", "original sealed split")
	intakePath := flags.String("intake", "", "private synthetic intake result")
	out := flags.String("out", "", "new output directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *freezePath == "" || *digestPath == "" || *splitPath == "" || *intakePath == "" || *out == "" {
		return errors.New(usage)
	}
	target := filepath.Clean(*out)
	if err := validateBenchmarkOutputDirectory(target, "holdout evidence"); err != nil {
		return err
	}
	digest, err := readRetainedFreezeDigest(*digestPath)
	if err != nil {
		return err
	}
	var freeze json.RawMessage
	if err := readBenchmarkFile(*freezePath, &freeze); err != nil {
		return fmt.Errorf("invalid freeze: %w", err)
	}
	splitData, err := os.ReadFile(*splitPath)
	if err != nil {
		return fmt.Errorf("read sealed split: %w", err)
	}
	var split splitManifest
	if err := decodeBenchmarkFile(bytes.NewReader(splitData), &split); err != nil {
		return fmt.Errorf("invalid sealed split: %w", err)
	}
	if !split.HoldoutSealed {
		return errors.New("expected the original sealed holdout split")
	}
	frozen, err := readScorecardFreeze(freeze, digest, split)
	if err != nil {
		return err
	}
	index, err := indexSplit(split)
	if err != nil {
		return err
	}
	plans, err := scorecardPlans(frozen, index, frozen.Cohorts[0])
	if err != nil {
		return err
	}

	// Keep the private intake closed until the retained freeze and split agree.
	var intake intakeResult
	if err := readBenchmarkFile(*intakePath, &intake); err != nil {
		return fmt.Errorf("invalid private intake result: %w", err)
	}
	if intake.Version != 1 || intake.EvidenceKind != "synthetic" {
		return errors.New("expected a versioned synthetic intake result")
	}
	intakeSHA, err := jsonDigest(intake.Split)
	if err != nil {
		return err
	}
	if intakeSHA != frozen.SplitSHA256 {
		return errors.New("intake result does not match the pinned sealed split")
	}
	evidence, err := selectHoldoutEvidence(intake, index, plans)
	if err != nil {
		return err
	}
	return publishHoldoutEvidence(target, splitData, evidence)
}

func selectHoldoutEvidence(intake intakeResult, index map[string]splitEpisode, plans map[string]scoredPlan) (holdoutEvidence, error) {
	evidence := holdoutEvidence{archives: []archive{}, costs: []observedCosts{}}
	seen := map[string]bool{}
	pairs := map[string]bool{}
	for _, row := range intake.Episodes {
		pin := index[row.ID]
		if pin.split != "holdout" {
			continue
		}
		if seen[row.ID] || row.Archive == nil || episodeID(*row.Archive) != row.ID ||
			row.ArchiveSHA256 != pin.ArchiveSHA256 || row.EnrollmentSHA256 != pin.EnrollmentSHA256 {
			return holdoutEvidence{}, fmt.Errorf("invalid or duplicate pinned holdout inventory row %q", row.ID)
		}
		if err := validateScorecardArchive(*row.Archive, pin); err != nil {
			return holdoutEvidence{}, fmt.Errorf("episode %q: %w", row.ID, err)
		}
		seen[row.ID] = true
		for _, pair := range pin.Pairs {
			pairs[pair] = true
		}
		evidence.archives = append(evidence.archives, *row.Archive)
		if row.PaidCosts == nil {
			continue
		}
		if _, _, err := inspectPaidCosts(plans[row.ID].policy, *row.Archive, *row.PaidCosts); err != nil {
			return holdoutEvidence{}, fmt.Errorf("episode %q: %w", row.ID, err)
		}
		// Validate telemetry attribution without changing the pinned archive.
		archiveCopy := *row.Archive
		if err := recordPaidOverhead(&archiveCopy, *row.PaidCosts); err != nil {
			return holdoutEvidence{}, fmt.Errorf("episode %q: %w", row.ID, err)
		}
		evidence.costs = append(evidence.costs, *row.PaidCosts)
	}
	for _, group := range intake.Split.Groups {
		if group.Split != "holdout" {
			continue
		}
		for _, episode := range group.Episodes {
			if !seen[episode.ID] {
				return holdoutEvidence{}, fmt.Errorf("missing pinned holdout inventory row %q", episode.ID)
			}
		}
	}
	var err error
	evidence.pairs, err = validateIndependentPairs(intake.Census.IndependentPairs, pairs)
	return evidence, err
}

func publishHoldoutEvidence(target string, split []byte, evidence holdoutEvidence) error {
	staged, err := os.MkdirTemp(filepath.Dir(target), ".holdout-evidence-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := os.WriteFile(filepath.Join(staged, "split.json"), split, 0600); err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data any
	}{
		{"holdout-archives.json", evidence.archives},
		{"holdout-costs.json", evidence.costs},
		{"independent-pairs.json", evidence.pairs},
	} {
		data, err := json.Marshal(file.data)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(staged, file.name), append(data, '\n'), 0600); err != nil {
			return err
		}
	}
	return publishBenchmarkDirectory(staged, target, "holdout evidence")
}
