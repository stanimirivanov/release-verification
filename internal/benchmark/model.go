package benchmark

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Keep the owner document with the reviewed crosswalk to the benchmark's
// decision, candidate, environment and historical control identities.
type argusEvidence struct {
	Episode              string            `json:"episode"`
	SHA256               string            `json:"sha256"`
	TrainingSHA256       string            `json:"trainingIndexSHA256"`
	TrainingReplaySHA256 string            `json:"trainingReplaySHA256"`
	ManifestSHA256       string            `json:"manifestSHA256"`
	History              map[string]string `json:"history"`
	CandidateIDs         map[string]string `json:"candidateIds"`
	EnvironmentIDs       map[string]string `json:"environmentIds"`
	Decision             json.RawMessage   `json:"decision"`
}

type decisionEvidence struct {
	APIVersion           string `json:"apiVersion"`
	TrainingSHA256       string `json:"trainingIndexSha256"`
	TrainingReplaySHA256 string `json:"trainingReplaySha256"`
	Costs                struct {
		APIVersion string `json:"apiVersion"`
		Episodes   []struct {
			ID              string    `json:"id"`
			FeatureCutoffAt time.Time `json:"featureCutoffAt"`
			ManifestSHA256  string    `json:"manifestSha256"`
			Environments    []struct {
				ID              string `json:"key"`
				SetupDurationMS int64  `json:"setupDurationMs"`
			} `json:"environments"`
			Tests []struct {
				ID           string   `json:"id"`
				Environment  string   `json:"environment"`
				DurationMS   int64    `json:"durationMs"`
				Source       string   `json:"source"`
				Dependencies []string `json:"dependencies"`
			} `json:"tests"`
		} `json:"episodes"`
	} `json:"costs"`
	Abstention struct {
		APIVersion            string   `json:"apiVersion"`
		FitEpisodeIDs         []string `json:"fitEpisodeIds"`
		CalibrationEpisodeIDs []string `json:"calibrationEpisodeIds"`
		Episodes              []struct {
			ID           string   `json:"id"`
			Mode         string   `json:"mode"`
			State        string   `json:"evidenceState"`
			CandidateIDs []string `json:"candidateTestIds"`
			RequiredIDs  []string `json:"requiredTestIds"`
			Tests        []struct {
				ID          string   `json:"id"`
				Probability *float64 `json:"probability"`
				Reasons     []string `json:"reasons"`
			} `json:"tests"`
		} `json:"episodes"`
	} `json:"abstention"`
}

func modelOrder(p preparedEpisode, entry splitEpisode, dependency []string) ([]string, string, bool, error) {
	if p.Model == nil {
		p.Model = &modelInput{Status: "unavailable"}
	}
	full := p.DependencyDecision == "full-control"
	switch p.Model.Status {
	case "unavailable", "timeout":
		if p.Model.Evidence != nil {
			return nil, "", false, errors.New("unavailable model cannot supply decision evidence")
		}
		fallback := dependencyArm
		if full {
			fallback = controlArm
		}
		return dependency, fallback + ":model-" + p.Model.Status, full, nil
	case "available":
	default:
		return nil, "", false, errors.New("unknown model decision state")
	}
	if p.Model.Evidence == nil {
		return nil, "", false, errors.New("available Argus model requires pinned owner evidence")
	}
	order, abstain, err := readModelOrder(p, entry, *p.Model.Evidence)
	if err != nil {
		return nil, "", false, err
	}
	if abstain {
		return dependency, "full-control:argus-abstention", true, nil
	}
	if full {
		return dependency, "full-control:dependency-policy", true, nil
	}
	return order, "", false, nil
}

func readModelOrder(p preparedEpisode, entry splitEpisode, source argusEvidence) ([]string, bool, error) {
	invalid := errors.New("Argus decision evidence does not match the reviewed episode, history, candidates or costs")
	if source.Episode == "" || !sha256Text(source.TrainingSHA256) || !sha256Text(source.TrainingReplaySHA256) || !sha256Text(source.ManifestSHA256) ||
		len(source.CandidateIDs) != len(p.checks) || len(source.EnvironmentIDs) != len(p.Estimate.Setup) {
		return nil, false, invalid
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, source.Decision); err != nil || fmt.Sprintf("%x", sha256.Sum256(compact.Bytes())) != source.SHA256 {
		return nil, false, errors.New("Argus decision does not match pinned SHA-256")
	}
	var evidence decisionEvidence
	if err := json.Unmarshal(source.Decision, &evidence); err != nil {
		return nil, false, fmt.Errorf("read Argus decision evidence: %w", err)
	}
	if evidence.APIVersion != "argus.dev/predictive-decisions/v1" || evidence.TrainingSHA256 != source.TrainingSHA256 || evidence.TrainingReplaySHA256 != source.TrainingReplaySHA256 ||
		evidence.Costs.APIVersion != "argus.dev/predictive-stage-cost/v1" || evidence.Abstention.APIVersion != "argus.dev/predictive-abstention/v1" {
		return nil, false, invalid
	}
	if err := verifyModelHistory(evidence, source, entry); err != nil {
		return nil, false, err
	}
	known := map[string]string{}
	for id, argusID := range source.CandidateIDs {
		if _, ok := p.checks[id]; !ok || argusID == "" || known[argusID] != "" {
			return nil, false, invalid
		}
		known[argusID] = id
	}
	if !verifyModelCosts(evidence, source, entry.FeatureCutoff, p, known) {
		return nil, false, invalid
	}
	return rankByModel(evidence, source, p, known)
}

func sha256Text(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func verifyModelHistory(evidence decisionEvidence, source argusEvidence, entry splitEpisode) error {
	seen := map[string]bool{}
	for argusID, id := range source.History {
		if argusID == "" || seen[id] || !slices.Contains(entry.History, id) {
			return errors.New("Argus training crosswalk includes duplicate or ineligible history")
		}
		seen[id] = true
	}
	seen = map[string]bool{}
	for _, id := range append(slices.Clone(evidence.Abstention.FitEpisodeIDs), evidence.Abstention.CalibrationEpisodeIDs...) {
		if _, known := source.History[id]; !known || seen[id] {
			return errors.New("Argus fit or calibration history does not match the pre-cutoff crosswalk")
		}
		seen[id] = true
	}
	return nil
}

func verifyModelCosts(evidence decisionEvidence, source argusEvidence, cutoff time.Time, p preparedEpisode, known map[string]string) bool {
	var found bool
	for _, stage := range evidence.Costs.Episodes {
		if stage.ID != source.Episode {
			continue
		}
		if found || !stage.FeatureCutoffAt.Equal(cutoff) || stage.ManifestSHA256 != source.ManifestSHA256 ||
			len(stage.Tests) != len(known) || len(stage.Environments) != len(source.EnvironmentIDs) {
			return false
		}
		found = true
		setups := map[string]int64{}
		for env, argusID := range source.EnvironmentIDs {
			value, ok := p.Estimate.Setup[env]
			if _, duplicate := setups[argusID]; duplicate || !ok || argusID == "" {
				return false
			}
			setups[argusID] = value
		}
		for _, env := range stage.Environments {
			if setup, ok := setups[env.ID]; !ok || setup != env.SetupDurationMS {
				return false
			}
			delete(setups, env.ID)
		}
		seen := map[string]bool{}
		for _, cost := range stage.Tests {
			id, ok := known[cost.ID]
			row := p.checks[id]
			if !ok || seen[cost.ID] || cost.DurationMS != p.Estimate.Checks[id] || cost.Environment != source.EnvironmentIDs[row.Environment] ||
				(cost.Source != "training-p90" && cost.Source != "reviewed-cold-start") || (cost.Source == "training-p90" && len(source.History) == 0) {
				return false
			}
			prerequisites := []string{}
			for _, id := range row.Prerequisites {
				prerequisites = append(prerequisites, source.CandidateIDs[id])
			}
			slices.Sort(prerequisites)
			if !slices.Equal(slices.Compact(prerequisites), cost.Dependencies) {
				return false
			}
			seen[cost.ID] = true
		}
	}
	return found
}

func rankByModel(evidence decisionEvidence, source argusEvidence, p preparedEpisode, known map[string]string) ([]string, bool, error) {
	invalid := errors.New("Argus abstention evidence does not account for the complete eligible set")
	var found, abstain bool
	var scores map[string]float64
	for _, gate := range evidence.Abstention.Episodes {
		if gate.ID != source.Episode {
			continue
		}
		if found || !slices.Equal(slices.Sorted(maps.Keys(known)), gate.CandidateIDs) {
			return nil, false, invalid
		}
		found = true
		if gate.Mode == "full-control" {
			if !slices.Equal(gate.CandidateIDs, gate.RequiredIDs) || (gate.State != "calibrated" && gate.State != "unavailable") {
				return nil, false, invalid
			}
			abstain = true
			continue
		}
		if gate.Mode != "eligible" || gate.State != "calibrated" || len(gate.RequiredIDs) != 0 || len(gate.Tests) != len(known) {
			return nil, false, invalid
		}
		scores = make(map[string]float64, len(gate.Tests))
		for _, test := range gate.Tests {
			id, ok := known[test.ID]
			if _, duplicate := scores[id]; duplicate || !ok || test.Probability == nil || *test.Probability < 0 || *test.Probability > 1 || len(test.Reasons) > 0 {
				return nil, false, invalid
			}
			scores[id] = *test.Probability / float64(p.Estimate.Checks[id])
		}
	}
	if !found {
		return nil, false, invalid
	}
	if abstain {
		return nil, true, nil
	}
	order := slices.Collect(maps.Keys(p.checks))
	slices.SortFunc(order, func(a, b string) int {
		if c := cmp.Compare(scores[b], scores[a]); c != 0 {
			return c
		}
		return cmp.Compare(source.CandidateIDs[a], source.CandidateIDs[b])
	})
	return order, false, nil
}
