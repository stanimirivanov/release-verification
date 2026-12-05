package benchmark

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func stageDecisionTraining(path, staged string, target splitEpisode, controls map[string]reviewedControl, history map[string]historyLink) (string, []byte, error) {
	data, err := readDecisionFile(path, 1<<20)
	if err != nil {
		return "", nil, err
	}
	var index struct {
		APIVersion   string    `json:"apiVersion"`
		HoldoutStart time.Time `json:"holdoutStart"`
		HoldoutEnd   time.Time `json:"holdoutEnd"`
		Episodes     []struct {
			ID           string   `json:"id"`
			Observations []string `json:"observations"`
		} `json:"episodes"`
	}
	if err := decode(bytes.NewReader(data), &index); err != nil {
		return "", nil, fmt.Errorf("read Argus training index: %w", err)
	}
	const (
		maxEpisodes     = 1000
		maxGroupEntries = 100
		maxObservations = 10000
	)
	invalid := errors.New("Argus training index does not match the complete reviewed pre-cutoff controls")
	if index.APIVersion != "argus.dev/predictive-dataset-index/v1" || !beforeCutoff(index.HoldoutStart, target.FeatureCutoff) ||
		!target.FeatureCutoff.Before(index.HoldoutEnd) || index.Episodes == nil || len(index.Episodes) > maxEpisodes || history == nil ||
		len(index.Episodes) != len(target.History) || len(history) != len(target.History) {
		return "", nil, invalid
	}
	source, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", nil, err
	}
	defer source.Close()
	if err := os.Mkdir(staged, 0700); err != nil {
		return "", nil, err
	}
	name := filepath.Base(path)
	stagedIndex := filepath.Join(staged, name)
	if err := os.WriteFile(stagedIndex, data, 0600); err != nil {
		return "", nil, err
	}
	eligible := make(map[string]bool, len(target.History))
	for _, id := range target.History {
		eligible[id] = true
	}
	observations := 0
	for _, row := range index.Episodes {
		observations += len(row.Observations)
		link := history[row.ID]
		control, known := controls[link.Episode]
		if !known || !eligible[link.Episode] || control.digest != link.ArchiveSHA256 || control.CompletedAt == nil ||
			!control.CompletedAt.Before(target.FeatureCutoff) || observations > maxObservations ||
			len(row.Observations) == 0 || len(row.Observations) > maxGroupEntries || len(row.Observations) != len(link.Observations) {
			return "", nil, invalid
		}
		delete(eligible, link.Episode)
		seen := map[string]bool{}
		for _, name := range row.Observations {
			digest, err := stageReviewedObservation(source, name, staged, index.HoldoutStart, *control.CompletedAt, link)
			if err != nil {
				return "", nil, err
			}
			if seen[digest] {
				return "", nil, invalid
			}
			seen[digest] = true
		}
	}
	return stagedIndex, data, nil
}

func stageReviewedObservation(source *os.Root, name, staged string, cutoff, controlCompleted time.Time, link historyLink) (string, error) {
	if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
		return "", errors.New("Argus observation must remain inside the training archive")
	}
	file, err := source.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := readDecisionInput(file, decisionDocumentLimit)
	if err != nil {
		return "", err
	}
	var header struct {
		SHA256      string `json:"sha256"`
		Observation struct {
			FeatureCutoffAt    time.Time `json:"featureCutoffAt"`
			ControlCompletedAt time.Time `json:"controlCompletedAt"`
		} `json:"observation"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return "", fmt.Errorf("read Argus training observation: %w", err)
	}
	obs := header.Observation
	if obs.FeatureCutoffAt.IsZero() || !obs.FeatureCutoffAt.Before(cutoff) || obs.ControlCompletedAt.IsZero() ||
		!obs.ControlCompletedAt.Before(cutoff) || obs.ControlCompletedAt.After(controlCompleted) {
		return "", errors.New("Argus training observation is outside the reviewed pre-cutoff control window")
	}
	if !sha256Text(header.SHA256) || !sha256Text(link.Observations[header.SHA256]) {
		return "", errors.New("Argus training observation does not match the reviewed history")
	}
	destination := filepath.Join(staged, name)
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return "", err
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = out.Write(data)
	if err := errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	return header.SHA256, nil
}
