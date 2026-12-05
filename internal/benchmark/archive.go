// Package benchmark reconciles M2 evidence and freezes the M4 corpus split.
package benchmark

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

type pullRequest struct {
	Provider string `json:"provider"`
	Number   int    `json:"number"`
}

type lineage struct {
	Cohort     string        `json:"cohort"`
	EnrolledAt time.Time     `json:"enrolledAt"`
	Linked     []pullRequest `json:"linkedPullRequests,omitempty"`
}

type check struct {
	Identity      string        `json:"registrationIdentity"`
	Required      *bool         `json:"required"`
	Prerequisites []string      `json:"prerequisites"`
	Seed          string        `json:"seed"`
	Environment   string        `json:"environment"`
	Criticality   string        `json:"criticality,omitempty"`
	Scenario      live.Scenario `json:"scenario"`
}

type runnerCost struct {
	Producer         string `json:"producer"`
	AttemptID        string `json:"attemptID"`
	PaidMilliseconds *int64 `json:"paidMilliseconds"`
	Source           string `json:"source"`
}

type observation struct {
	Report      *live.Report `json:"report,omitempty"`
	RunnerCosts []runnerCost `json:"runnerCosts,omitempty"`
}

type enrollment struct {
	live.Input
	Lineage     lineage                 `json:"lineage"`
	Snapshot    registration.Population `json:"snapshot"`
	Eligible    []check                 `json:"eligible"`
	CompletedAt *time.Time              `json:"completedAt,omitempty"`
}

type sourceEvidence struct {
	enrollment
	Observations []observation `json:"observations"`
}

type archivedCheck struct {
	check
	observation
	Finding       string   `json:"finding"`
	Exclusions    []string `json:"exclusions"`
	CostsComplete bool     `json:"costsComplete"`
}

type archive struct {
	enrollment
	Version         int             `json:"version"`
	Checks          []archivedCheck `json:"checks"`
	ControlComplete bool            `json:"controlComplete"`
	CostsComplete   bool            `json:"costsComplete"`
	PaidOverhead    *observedCosts  `json:"incompletePaidOverhead,omitempty"`
	Exclusions      []string        `json:"exclusions"`
}

func Run(args []string, in io.Reader, out io.Writer) error {
	const usage = "usage: rv benchmark intake|archive|import-costs|split|census|freeze|extract-freeze-projection|freeze-intake|decision-policy|decision-policy-batch|replay|scorecard|scorecard-offline|extract-holdout"
	if len(args) > 0 && args[0] == "freeze-intake" {
		return runFreezeIntake(args[1:])
	}
	if len(args) > 0 && args[0] == "decision-policy" {
		return runDecisionPolicy(args[1:])
	}
	if len(args) > 0 && args[0] == "decision-policy-batch" {
		return runDecisionPolicyBatch(args[1:])
	}
	if len(args) > 0 && args[0] == "extract-holdout" {
		return runExtractHoldout(args[1:])
	}
	if len(args) > 0 && args[0] == "scorecard-offline" {
		return runScorecardOffline(args[1:], out)
	}
	if len(args) != 1 {
		return errors.New(usage)
	}
	switch args[0] {
	case "intake":
		return runIntake(in, out)
	case "extract-freeze-projection":
		return runExtractFreezeProjection(in, out)
	case "import-costs":
		return runCostImport(in, out)
	case "archive":
		var source sourceEvidence
		if err := decode(in, &source); err != nil {
			return err
		}
		result, err := buildArchive(source)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	case "split":
		var source struct {
			Episodes    []archive            `json:"episodes"`
			Unarchived  []unarchivedRevision `json:"unarchived,omitempty"`
			SealHoldout bool                 `json:"sealHoldout,omitempty"`
		}
		if err := decode(in, &source); err != nil {
			return err
		}
		result, err := buildSplit(source.Episodes, source.Unarchived)
		if err != nil {
			return err
		}
		if source.SealHoldout {
			result.sealHoldout()
		}
		return json.NewEncoder(out).Encode(result)
	case "freeze":
		return runFreeze(in, out)
	case "replay":
		return runReplay(in, out)
	case "scorecard":
		return runScorecard(in, out)
	case "census":
		var source struct {
			Episodes         []archive      `json:"episodes"`
			Split            splitManifest  `json:"split"`
			IndependentPairs []reviewedPair `json:"independentPairs,omitempty"`
		}
		if err := decode(in, &source); err != nil {
			return err
		}
		result, err := holdoutCensus(source.Split, source.Episodes, source.IndependentPairs)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	default:
		return errors.New(usage)
	}
}

func readBenchmarkFile(path string, value any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return decodeBenchmarkFile(file, value)
}

func decodeBenchmarkFile(in io.Reader, value any) error {
	// Native archive digests include the original number tokens of opaque runner outputs.
	numbers := jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(func(data []byte, target *any) error {
		return decode(bytes.NewReader(data), target)
	}))
	return jsonv2.UnmarshalRead(in, value, json.DefaultOptionsV1(), jsonv2.RejectUnknownMembers(true),
		jsonv2.MatchCaseInsensitiveNames(false), jsontext.AllowDuplicateNames(false), numbers)
}

func decode(in io.Reader, value any) error {
	decoder := json.NewDecoder(in)
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	return nil
}

func validateEnrollment(source enrollment) error {
	if err := source.Input.Validate(); err != nil {
		return err
	}
	if source.Identity != "" || source.Scenario != nil || source.Input.PR != source.Snapshot.PR {
		return errors.New("episode must match the full PR snapshot and declare scenarios per check")
	}
	if err := source.Snapshot.Verify(); err != nil {
		return err
	}
	switch source.Lineage.Cohort {
	case "natural", "pilot", "seeded":
	default:
		return errors.New("lineage cohort must be natural, pilot or seeded")
	}
	if source.Lineage.EnrolledAt.IsZero() || (source.CompletedAt != nil && source.CompletedAt.Before(source.Lineage.EnrolledAt)) {
		return errors.New("expected enrollment time and, if known, a later control completion time")
	}
	return nil
}

func buildArchive(source sourceEvidence) (archive, error) {
	if err := validateEnrollment(source.enrollment); err != nil {
		return archive{}, err
	}
	eligible, err := reconcile(source.Snapshot, source.Eligible)
	if err != nil {
		return archive{}, err
	}
	observations := make(map[string]observation, len(source.Observations))
	for _, obs := range source.Observations {
		if obs.Report == nil {
			return archive{}, errors.New("observation missing M2 report")
		}
		id := obs.Report.Request.Identity
		if _, ok := eligible[id]; !ok {
			return archive{}, fmt.Errorf("observation outside the eligible manifest: %q", id)
		}
		if _, exists := observations[id]; exists {
			return archive{}, fmt.Errorf("multiple M2 reports for %q; supply the final report with all attempts", id)
		}
		observations[id] = obs
	}

	result := archive{
		enrollment: source.enrollment, Version: 1, ControlComplete: true, CostsComplete: true,
		Checks: []archivedCheck{}, Exclusions: []string{},
	}
	for _, item := range source.Snapshot.Obligations {
		id := item.Identity()
		row := archiveCheck(source, item.Receipt, eligible[id], observations[id])
		result.Checks = append(result.Checks, row)
		if row.Finding == "incomplete" || row.Finding == "contradiction" {
			result.ControlComplete = false
		}
		result.CostsComplete = result.CostsComplete && row.CostsComplete
	}
	if len(result.Checks) == 0 {
		result.ControlComplete, result.CostsComplete = false, false
		result.Exclusions = append(result.Exclusions, "empty eligible population")
	} else if !result.ControlComplete {
		result.Exclusions = append(result.Exclusions, "incomplete or contradictory full control")
	}
	if !result.CostsComplete {
		result.Exclusions = append(result.Exclusions, "runner costs incomplete")
	}
	if source.CompletedAt == nil {
		result.Exclusions = append(result.Exclusions, "control completion time unavailable")
	}
	if source.Lineage.Cohort != "natural" {
		result.Exclusions = append(result.Exclusions, source.Lineage.Cohort+" cohort")
	}
	return result, nil
}

func reconcile(pop registration.Population, checks []check) (map[string]check, error) {
	eligible := make(map[string]check, len(checks))
	population := make(map[string]bool, len(pop.Obligations))
	for _, item := range pop.Obligations {
		population[item.Identity()] = true
	}
	for _, row := range checks {
		id := row.Identity
		if !population[id] {
			return nil, fmt.Errorf("eligible check outside the source snapshot: %q", id)
		}
		if _, exists := eligible[id]; exists {
			return nil, fmt.Errorf("duplicate eligible check %q", id)
		}
		if row.Required == nil || strings.TrimSpace(row.Environment) == "" || strings.TrimSpace(row.Seed) == "" || row.Scenario.Config == nil || len(row.Scenario.Start) == 0 {
			return nil, fmt.Errorf("check %q requires a required flag, input seed, environment and scenario", id)
		}
		switch row.Criticality {
		case "", "unknown", "critical", "non-critical":
		default:
			return nil, fmt.Errorf("invalid owner criticality for %q", id)
		}
		eligible[id] = row
	}
	for _, item := range pop.Obligations {
		if _, ok := eligible[item.Identity()]; !ok {
			return nil, fmt.Errorf("missing eligible check %q from source snapshot", item.Identity())
		}
	}
	visited := make(map[string]bool, len(checks))
	visiting := make(map[string]bool)
	var visit func(id string) error
	visit = func(id string) error {
		if visited[id] {
			return nil
		}
		if visiting[id] {
			return fmt.Errorf("prerequisite cycle at %q", id)
		}
		visiting[id] = true
		for _, prerequisite := range eligible[id].Prerequisites {
			if _, ok := eligible[prerequisite]; !ok {
				return fmt.Errorf("prerequisite %q for %q is outside the eligible population", prerequisite, id)
			}
			if err := visit(prerequisite); err != nil {
				return err
			}
		}
		delete(visiting, id)
		visited[id] = true
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(eligible)) {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return eligible, nil
}

func archiveCheck(source sourceEvidence, receipt registration.Receipt, check check, obs observation) archivedCheck {
	row := archivedCheck{check: check, observation: obs, Finding: "incomplete", Exclusions: []string{}}
	if obs.Report == nil {
		row.Exclusions = append(row.Exclusions, "no paired live report")
		return row
	}

	input := source.Input
	input.Identity = check.Identity
	review, err := live.Review(*obs.Report, input, receipt, source.Snapshot.SnapshotRevision, check.Scenario)
	if err != nil {
		row.Exclusions = append(row.Exclusions, err.Error())
		return row
	}
	switch {
	case review.Contradiction != "":
		row.Finding = "contradiction"
		row.Exclusions = append(row.Exclusions, review.Contradiction)
	case review.Report.Finding == "unresolved":
		row.Exclusions = append(row.Exclusions, review.Report.Reason)
	case review.Report.Finding == live.NewlyExposedFailure && review.CandidateFailures < 2:
		row.Exclusions = append(row.Exclusions, "candidate assertion failure lacks an agreeing repeat")
	default:
		row.Finding = review.Report.Finding
	}
	row.CostsComplete, err = auditCosts(review.Report.Attempts, obs.RunnerCosts)
	if err != nil {
		row.Exclusions = append(row.Exclusions, err.Error())
	} else if !row.CostsComplete {
		row.Exclusions = append(row.Exclusions, "runner costs incomplete")
	}
	return row
}

func auditCosts(attempts []live.Attempt, costs []runnerCost) (bool, error) {
	keys := make(map[[2]string]bool)
	for _, attempt := range attempts {
		keys[[2]string{attempt.Producer, attempt.ID}] = true
	}
	for _, cost := range costs {
		key := [2]string{cost.Producer, cost.AttemptID}
		if !keys[key] || cost.AttemptID == "" || cost.Producer == "" || cost.PaidMilliseconds == nil || *cost.PaidMilliseconds < 0 || strings.TrimSpace(cost.Source) == "" {
			return false, fmt.Errorf("invalid, duplicate or unmatched runner cost for %q/%q", cost.Producer, cost.AttemptID)
		}
		delete(keys, key)
	}
	return len(attempts) > 0 && len(keys) == 0, nil
}
