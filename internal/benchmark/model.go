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

const decisionRequestVersion = "argus.dev/predictive-decisions-request/v1"

// Keep the owner document and the reviewed crosswalk to the benchmark population.
type argusEvidence struct {
	Episode              string                 `json:"episode"`
	SHA256               string                 `json:"sha256"`
	ProducerRevision     string                 `json:"producerRevision"`
	RequestVersion       string                 `json:"requestVersion"`
	RequestSHA256        string                 `json:"requestSHA256"`
	ConstraintsSHA256    string                 `json:"constraintsSHA256"`
	TrainingSHA256       string                 `json:"trainingIndexSHA256"`
	TrainingReplaySHA256 string                 `json:"trainingReplaySHA256"`
	ManifestSHA256       string                 `json:"manifestSHA256"`
	History              map[string]historyLink `json:"history"`
	CandidateIDs         map[string]string      `json:"candidateIds"`
	EnvironmentIDs       map[string]string      `json:"environmentIds"`
	AdditionalCheckMS    map[string]*int64      `json:"additionalCheckMilliseconds"`
	Decision             json.RawMessage        `json:"decision"`
}

type historyLink struct {
	Episode       string            `json:"episode"`
	ArchiveSHA256 string            `json:"archiveSHA256"`
	Observations  map[string]string `json:"observations"`
}

type reviewedControl struct {
	enrollment
	digest string
}

type decisionEvidence struct {
	APIVersion           string          `json:"apiVersion"`
	RequestSHA256        string          `json:"requestSha256"`
	TrainingSHA256       string          `json:"trainingIndexSha256"`
	TrainingReplaySHA256 string          `json:"trainingReplaySha256"`
	TrainingReplay       json.RawMessage `json:"trainingReplay"`
	Costs                struct {
		APIVersion        string `json:"apiVersion"`
		ConstraintsSHA256 string `json:"constraintsSha256"`
		Episodes          []struct {
			ID              string    `json:"id"`
			FeatureCutoffAt time.Time `json:"featureCutoffAt"`
			ReviewedAt      time.Time `json:"reviewedAt"`
			ReviewID        string    `json:"reviewId"`
			ReviewedBy      string    `json:"reviewedBy"`
			ManifestSHA256  string    `json:"manifestSha256"`
			Environments    []struct {
				ID              string `json:"key"`
				SetupDurationMS *int64 `json:"setupDurationMs"`
			} `json:"environments"`
			Tests []struct {
				ID           string   `json:"id"`
				Environment  string   `json:"environment"`
				DurationMS   int64    `json:"durationMs"`
				ColdStartMS  int64    `json:"coldStartDurationMs"`
				Samples      *int     `json:"samples"`
				Source       string   `json:"source"`
				Dependencies []string `json:"dependencies"`
			} `json:"tests"`
		} `json:"episodes"`
	} `json:"costs"`
	Abstention struct {
		APIVersion            string      `json:"apiVersion"`
		CalibrationVersion    string      `json:"calibrationVersion"`
		MinimumBinExamples    int         `json:"minimumBinExamples"`
		FitEpisodeIDs         []string    `json:"fitEpisodeIds"`
		CalibrationEpisodeIDs []string    `json:"calibrationEpisodeIds"`
		Episodes              []ownerGate `json:"episodes"`
	} `json:"abstention"`
}

type ownerGate struct {
	ID           string      `json:"id"`
	Mode         string      `json:"mode"`
	State        string      `json:"evidenceState"`
	CandidateIDs []string    `json:"candidateTestIds"`
	RequiredIDs  []string    `json:"requiredTestIds"`
	Tests        []ownerTest `json:"tests"`
}

type ownerTest struct {
	ID             string   `json:"id"`
	RepositoryKey  string   `json:"repositoryKey"`
	Family         string   `json:"family"`
	Probability    *float64 `json:"probability"`
	Calibration    string   `json:"calibrationSource"`
	PriorControls  *int     `json:"priorControls"`
	CohortExamples *int     `json:"cohortExamples"`
	CalibrationBin *int     `json:"calibrationBin"`
	BinExamples    *int     `json:"binExamples"`
	Reasons        []string `json:"reasons"`
}

type ownerTrainingReplay struct {
	Start    time.Time `json:"windowStartAt"`
	End      time.Time `json:"windowEndAt"`
	Episodes []struct {
		ID           string    `json:"id"`
		Provider     string    `json:"provider"`
		PullRequest  int       `json:"pullRequest"`
		Base         string    `json:"base"`
		Head         string    `json:"head"`
		Cutoff       time.Time `json:"featureCutoffAt"`
		Observations []struct {
			SHA256      string    `json:"sha256"`
			Coordinates string    `json:"coordinates"`
			AttemptID   string    `json:"controlAttemptId"`
			StartedAt   time.Time `json:"controlStartedAt"`
			CompletedAt time.Time `json:"controlCompletedAt"`
		} `json:"observations"`
	} `json:"episodes"`
}

func modelOrder(p preparedEpisode, entry splitEpisode, dependency []string, controls map[string]reviewedControl, producer string) ([]string, string, bool, error) {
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
	order, abstain, err := readModelOrder(p, entry, *p.Model.Evidence, controls, producer)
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

func readModelOrder(p preparedEpisode, entry splitEpisode, source argusEvidence, controls map[string]reviewedControl, producer string) ([]string, bool, error) {
	invalid := errors.New("Argus decision evidence does not match the reviewed episode, history, candidates or costs")
	if source.Episode == "" || source.ProducerRevision != producer || source.RequestVersion != decisionRequestVersion ||
		!sha256Text(source.RequestSHA256) || !sha256Text(source.ConstraintsSHA256) || !sha256Text(source.TrainingSHA256) ||
		!sha256Text(source.TrainingReplaySHA256) || !sha256Text(source.ManifestSHA256) ||
		len(source.CandidateIDs) != len(p.checks) || len(source.EnvironmentIDs) != len(p.Estimate.Setup) ||
		len(source.AdditionalCheckMS) != len(p.checks) {
		return nil, false, invalid
	}
	if !matchesJSONDigest(source.Decision, source.SHA256) {
		return nil, false, errors.New("Argus decision does not match pinned SHA-256")
	}
	var evidence decisionEvidence
	if err := json.Unmarshal(source.Decision, &evidence); err != nil {
		return nil, false, fmt.Errorf("read Argus decision evidence: %w", err)
	}
	if evidence.APIVersion != "argus.dev/predictive-decisions/v1" || evidence.RequestSHA256 != source.RequestSHA256 ||
		evidence.TrainingSHA256 != source.TrainingSHA256 || evidence.TrainingReplaySHA256 != source.TrainingReplaySHA256 ||
		evidence.Costs.APIVersion != "argus.dev/predictive-stage-cost/v1" || evidence.Costs.ConstraintsSHA256 != source.ConstraintsSHA256 ||
		evidence.Abstention.APIVersion != "argus.dev/predictive-abstention/v1" ||
		evidence.Abstention.CalibrationVersion != "argus.dev/predictive-calibration/v1" || evidence.Abstention.MinimumBinExamples <= 0 {
		return nil, false, invalid
	}
	if err := verifyModelHistory(evidence, source, p, entry, controls); err != nil {
		return nil, false, err
	}
	known := map[string]string{}
	for id, argusID := range source.CandidateIDs {
		if _, ok := p.checks[id]; !ok || !sha256Text(argusID) || known[argusID] != "" {
			return nil, false, invalid
		}
		known[argusID] = id
	}
	if !verifyModelCosts(evidence, source, entry.FeatureCutoff, p, known) {
		return nil, false, invalid
	}
	return rankByModel(evidence, source, p, known)
}

func matchesJSONDigest(data json.RawMessage, digest string) bool {
	var compact bytes.Buffer
	return json.Compact(&compact, data) == nil && fmt.Sprintf("%x", sha256.Sum256(compact.Bytes())) == digest
}

func sha256Text(value string) bool {
	return len(value) == 64 && hexText(value)
}

func gitRevision(value string) bool {
	return (len(value) == 40 || len(value) == 64) && hexText(value)
}

func hexText(value string) bool {
	if strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func verifyModelHistory(evidence decisionEvidence, source argusEvidence, p preparedEpisode, entry splitEpisode, controls map[string]reviewedControl) error {
	invalid := errors.New("Argus training evidence does not match the complete reviewed pre-cutoff controls")
	var replay ownerTrainingReplay
	if !matchesJSONDigest(evidence.TrainingReplay, source.TrainingReplaySHA256) ||
		decode(bytes.NewReader(evidence.TrainingReplay), &replay) != nil || replay.Episodes == nil ||
		!beforeCutoff(replay.Start, entry.FeatureCutoff) || !entry.FeatureCutoff.Before(replay.End) ||
		source.History == nil || len(source.History) != len(entry.History) || len(replay.Episodes) != len(entry.History) {
		return invalid
	}

	eligible := make(map[string]bool, len(entry.History))
	for _, id := range entry.History {
		eligible[id] = true
	}
	recordedObservations, recordedAttempts := map[string]bool{}, map[string]bool{}
	trainingIDs := make([]string, 0, len(replay.Episodes))
	var lastCutoff time.Time
	var lastID string
	for _, row := range replay.Episodes {
		link, found := source.History[row.ID]
		control, reviewed := controls[link.Episode]
		if !found || !reviewed || !eligible[link.Episode] || row.ID == "" || row.ID == source.Episode ||
			!sha256Text(link.ArchiveSHA256) || link.ArchiveSHA256 != control.digest ||
			row.Provider != strings.ToLower(control.Snapshot.Provider) || row.PullRequest != control.PR.Number ||
			row.Base != control.Base || row.Head != control.PR.Head || !row.Cutoff.Equal(control.Lineage.EnrolledAt) ||
			row.Provider == strings.ToLower(p.Enrollment.Snapshot.Provider) && row.PullRequest == p.Enrollment.PR.Number ||
			!row.Cutoff.Before(replay.Start) || row.Cutoff.Before(lastCutoff) ||
			row.Cutoff.Equal(lastCutoff) && row.ID <= lastID ||
			control.CompletedAt == nil || !control.CompletedAt.Before(entry.FeatureCutoff) ||
			len(row.Observations) == 0 || len(link.Observations) != len(row.Observations) {
			return invalid
		}
		delete(eligible, link.Episode)
		coordinates := map[string]bool{}
		for _, obs := range row.Observations {
			if !sha256Text(obs.SHA256) || !sha256Text(obs.Coordinates) || link.Observations[obs.SHA256] != obs.Coordinates ||
				obs.AttemptID == "" || recordedObservations[obs.SHA256] || recordedAttempts[obs.AttemptID] || coordinates[obs.Coordinates] ||
				obs.StartedAt.Before(row.Cutoff) || obs.CompletedAt.Before(obs.StartedAt) ||
				obs.CompletedAt.After(*control.CompletedAt) || !obs.CompletedAt.Before(replay.Start) {
				return invalid
			}
			recordedObservations[obs.SHA256], recordedAttempts[obs.AttemptID], coordinates[obs.Coordinates] = true, true, true
		}
		trainingIDs = append(trainingIDs, row.ID)
		lastCutoff, lastID = row.Cutoff, row.ID
	}

	fit, calibration := evidence.Abstention.FitEpisodeIDs, evidence.Abstention.CalibrationEpisodeIDs
	if fit == nil || calibration == nil ||
		(len(fit)+len(calibration) > 0 && (len(fit) < 2 || len(calibration) == 0 ||
			!slices.Equal(append(slices.Clone(fit), calibration...), trainingIDs))) {
		return invalid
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
			stage.ReviewedAt.IsZero() || !stage.ReviewedAt.Before(cutoff) || stage.ReviewID == "" || strings.TrimSpace(stage.ReviewedBy) == "" ||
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
			if setup, ok := setups[env.ID]; !ok || env.SetupDurationMS == nil || setup != *env.SetupDurationMS {
				return false
			}
			delete(setups, env.ID)
		}
		seen := map[string]bool{}
		for _, cost := range stage.Tests {
			id, ok := known[cost.ID]
			row := p.checks[id]
			added := source.AdditionalCheckMS[id]
			if !ok || seen[cost.ID] || added == nil || *added < 0 || *added > maxDurationMS ||
				cost.DurationMS < 1 || cost.DurationMS > maxDurationMS ||
				cost.DurationMS+*added != p.Estimate.Checks[id] || cost.Environment != source.EnvironmentIDs[row.Environment] ||
				!validOwnerCost(cost.Source, cost.DurationMS, cost.ColdStartMS, cost.Samples, len(source.History)) || cost.Dependencies == nil {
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

func validOwnerCost(source string, duration, coldStart int64, samples *int, trainingCount int) bool {
	if samples == nil || coldStart < 1 || coldStart > maxDurationMS {
		return false
	}
	switch source {
	case "training-p90":
		return *samples > 0 && *samples <= trainingCount
	case "reviewed-cold-start":
		return *samples == 0 && duration == coldStart
	default:
		return false
	}
}

func rankByModel(evidence decisionEvidence, source argusEvidence, p preparedEpisode, known map[string]string) ([]string, bool, error) {
	invalid := errors.New("Argus abstention evidence does not account for the complete eligible set")
	var target *ownerGate
	for _, gate := range evidence.Abstention.Episodes {
		if gate.ID != source.Episode {
			continue
		}
		if target != nil {
			return nil, false, invalid
		}
		target = &gate
	}
	if target == nil || target.RequiredIDs == nil || target.Tests == nil ||
		!slices.Equal(slices.Sorted(maps.Keys(known)), target.CandidateIDs) {
		return nil, false, invalid
	}
	full := target.Mode == "full-control"
	if (full && !slices.Equal(target.CandidateIDs, target.RequiredIDs)) ||
		(!full && (target.Mode != "eligible" || len(target.RequiredIDs) != 0)) {
		return nil, false, invalid
	}
	haveCalibration := len(evidence.Abstention.FitEpisodeIDs) > 0
	if target.State == "unavailable" && full && !haveCalibration && len(target.Tests) == 0 {
		return nil, true, nil
	}
	if target.State != "calibrated" || !haveCalibration || len(target.Tests) != len(known) {
		return nil, false, invalid
	}
	scores := make(map[string]float64, len(target.Tests))
	uncertain := false
	for _, test := range target.Tests {
		id, ok := known[test.ID]
		if _, duplicate := scores[id]; duplicate || !ok ||
			!validOwnerTest(test, len(source.History), evidence.Abstention.MinimumBinExamples) {
			return nil, false, invalid
		}
		uncertain = uncertain || len(test.Reasons) > 0
		scores[id] = *test.Probability / float64(p.Estimate.Checks[id])
	}
	if uncertain != full {
		return nil, false, invalid
	}
	if full {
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

func validOwnerTest(test ownerTest, trainingCount, minimumBinExamples int) bool {
	if !sha256Text(test.RepositoryKey) || (test.Family != "functional-api" && test.Family != "functional-ui") ||
		test.Probability == nil || *test.Probability < 0 || *test.Probability > 1 ||
		test.PriorControls == nil || *test.PriorControls < 0 || *test.PriorControls > trainingCount ||
		test.CohortExamples == nil || *test.CohortExamples < 0 ||
		test.BinExamples == nil || *test.BinExamples < 0 || *test.BinExamples > *test.CohortExamples ||
		test.CalibrationBin == nil || *test.CalibrationBin != min(int(*test.Probability*10), 9) ||
		(test.Calibration != "cohort" && test.Calibration != "global") || test.Reasons == nil {
		return false
	}
	var expected []string
	if *test.PriorControls == 0 {
		expected = append(expected, "cold-start")
	}
	if test.Calibration == "global" {
		expected = append(expected, "global-calibration")
	} else if *test.BinExamples < minimumBinExamples {
		expected = append(expected, "sparse-calibration-bin")
	}
	return slices.Equal(test.Reasons, expected)
}
