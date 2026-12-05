package benchmark

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/stanimirivanov/release-verification/internal/live"
)

type scorecardInput struct {
	Freeze           json.RawMessage `json:"freeze"`
	FreezeSHA256     string          `json:"freezeSHA256"`
	Split            splitManifest   `json:"split"`
	Archives         []archive       `json:"archives"`
	Costs            []observedCosts `json:"costs"`
	IndependentPairs []reviewedPair  `json:"independentPairs"`
}

type reviewedPair struct {
	Pair   string `json:"pair"`
	Source string `json:"source"`
}

type scorecard struct {
	Version                     int                     `json:"version"`
	FreezeSHA256                string                  `json:"freezeSHA256"`
	SplitSHA256                 string                  `json:"splitSHA256"`
	Comparator                  string                  `json:"comparator"`
	IndependentPairs            []reviewedPair          `json:"independentPairs"`
	Excluded                    []group                 `json:"excludedGroups"`
	Episodes                    []scoredEpisode         `json:"episodes"`
	UnassessableChangeConsumers []changeConsumer        `json:"unassessableChangeConsumers"`
	Caps                        map[string]scorecardCap `json:"caps"`
	Decision                    scorecardDecision       `json:"decision"`
}

type scoredEpisode struct {
	Episode         string            `json:"episode"`
	Group           string            `json:"group"`
	ArchiveSHA256   string            `json:"archiveSHA256"`
	PaidCostsSHA256 string            `json:"paidCostsSHA256,omitempty"`
	EvidenceGaps    []string          `json:"evidenceGaps"`
	Labels          []scorecardLabel  `json:"labels"`
	Replay          *comparisonReplay `json:"replay,omitempty"`

	change             string
	pairs              []string
	optional           bool
	requiredEstimateMS int64
}

type scorecardLabel struct {
	Registration string       `json:"registrationIdentity"`
	Expectation  expectation  `json:"expectation"`
	Pair         string       `json:"pair"`
	Criticality  string       `json:"criticality"`
	Finding      string       `json:"finding"`
	AttemptCosts []runnerCost `json:"attemptCosts"`
}

type scorecardCap struct {
	CapMS            int64                `json:"capMilliseconds"`
	All              scorecardView        `json:"all"`
	OptionalHeadroom scorecardView        `json:"optionalHeadroom"`
	ByPair           map[string]pairViews `json:"byPair"`
}

type pairViews struct {
	All              scorecardView `json:"all"`
	OptionalHeadroom scorecardView `json:"optionalHeadroom"`
}

func runScorecard(in io.Reader, out io.Writer) error {
	var input scorecardInput
	if err := decode(in, &input); err != nil {
		return err
	}
	return writeScorecard(input, out)
}

func writeScorecard(input scorecardInput, out io.Writer) error {
	result, err := buildScorecard(input)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func readScorecardFreeze(freeze json.RawMessage, digest string, split splitManifest) (frozenComparison, error) {
	frozen, err := readComparisonFreeze(freeze, digest)
	if err != nil {
		return frozenComparison{}, err
	}
	splitSHA, err := jsonDigest(split)
	if err != nil {
		return frozenComparison{}, err
	}
	if splitSHA != frozen.SplitSHA256 {
		return frozenComparison{}, errors.New("scorecard split does not match the pinned split")
	}
	if !reflect.DeepEqual(frozen.Decision, benchmarkDecisionRule()) ||
		frozen.PrimaryCapPercent != 50 || !slices.Equal(frozen.SensitivityCapPercents, []int{25, 75}) {
		return frozenComparison{}, errors.New("unsupported frozen scorecard decision rule or caps")
	}
	if len(frozen.Cohorts) != 1 || frozen.Cohorts[0].Cohort != "natural" || !slices.Contains(armNames[:3], frozen.Cohorts[0].Comparator) {
		return frozenComparison{}, errors.New("expected a frozen natural cohort and deterministic comparator")
	}
	return frozen, nil
}

func buildScorecard(input scorecardInput) (scorecard, error) {
	frozen, err := readScorecardFreeze(input.Freeze, input.FreezeSHA256, input.Split)
	if err != nil {
		return scorecard{}, err
	}
	cohort := frozen.Cohorts[0]
	index, err := indexSplit(input.Split)
	if err != nil {
		return scorecard{}, err
	}
	plans, err := scorecardPlans(frozen, index, cohort)
	if err != nil {
		return scorecard{}, err
	}
	archives, costs, err := scorecardEvidence(input, index)
	if err != nil {
		return scorecard{}, err
	}
	result := scorecard{Version: 1, FreezeSHA256: input.FreezeSHA256, SplitSHA256: frozen.SplitSHA256, Comparator: cohort.Comparator,
		Excluded: []group{}, Episodes: []scoredEpisode{}, Caps: map[string]scorecardCap{}}
	pairs := map[string]bool{}
	for _, group := range input.Split.Groups {
		if group.Split != "holdout" {
			if group.Split != "calibration" && group.Split != "training" {
				result.Excluded = append(result.Excluded, group)
			}
			continue
		}
		for _, e := range group.Episodes {
			a, aOK := archives[e.ID]
			c, cOK := costs[e.ID]
			row, err := scorecardEpisode(input.FreezeSHA256, plans[e.ID], cohort, index[e.ID], a, aOK, c, cOK)
			if err != nil {
				return scorecard{}, fmt.Errorf("episode %q: %w", e.ID, err)
			}
			result.Episodes = append(result.Episodes, row)
			for _, pair := range e.Pairs {
				pairs[pair] = true
			}
		}
	}
	result.IndependentPairs, err = validateIndependentPairs(input.IndependentPairs, pairs)
	if err != nil {
		return scorecard{}, err
	}
	complete, unassessable := reconcileHoldout(result.Episodes)
	result.UnassessableChangeConsumers = unassessable
	for _, share := range capShares {
		cap, ok := cohort.Caps[share]
		if !ok || cap < 0 {
			return scorecard{}, errors.New("missing or invalid frozen cap")
		}
		view, err := scoreAtCap(complete, share, cap, cohort.Comparator, slices.Sorted(maps.Keys(pairs)))
		if err != nil {
			return scorecard{}, err
		}
		result.Caps[share] = view
	}
	result.Decision = decideScorecard(result, frozen.Decision)
	return result, nil
}

func reconcileHoldout(rows []scoredEpisode) ([]scoredEpisode, []changeConsumer) {
	incompleteGroups := map[string]bool{}
	for _, row := range rows {
		if row.Replay == nil {
			incompleteGroups[row.Group] = true
		}
	}
	var complete []scoredEpisode
	unassessable := map[changeConsumer]bool{}
	for _, row := range rows {
		if !incompleteGroups[row.Group] {
			complete = append(complete, row)
			continue
		}
		for _, label := range row.Labels {
			if confirmed(label) {
				unassessable[changeConsumer{row.change, label.Expectation.Consumer, label.Pair}] = true
			}
		}
	}
	return complete, sortedChangeConsumers(unassessable)
}

type scoredPlan struct {
	episodePlan
	policy preparedEpisode
}

func scorecardPlans(frozen frozenComparison, index map[string]splitEpisode, cohort cohortPlan) (map[string]scoredPlan, error) {
	plans := map[string]scoredPlan{}
	changes := map[string]string{}
	for _, plan := range frozen.Schedules {
		e, ok := index[plan.Episode]
		if !ok || (e.split != "holdout" && e.split != "calibration") || plans[plan.Episode].Episode != "" ||
			e.split != plan.Split || e.groupID != plan.Group || e.Cohort != plan.Cohort ||
			e.ArchiveSHA256 != plan.ArchiveSHA256 || !sha256Text(e.ArchiveSHA256) ||
			!slices.Equal(e.History, plan.History) || len(e.Exclusions) != 0 ||
			plan.Policy.WorkerClass != cohort.WorkerClass || len(plan.Arms) != len(armNames) {
			return nil, fmt.Errorf("frozen schedule for %q does not match the pinned split", plan.Episode)
		}
		p, err := preparePolicy(plan.Policy, e)
		if err != nil {
			return nil, fmt.Errorf("frozen schedule for %q: %w", plan.Episode, err)
		}
		if err := verifyFrozenEpisode(plan, cohort, p); err != nil {
			return nil, fmt.Errorf("frozen schedule for %q: %w", e.ID, err)
		}
		if episodeID(archive{enrollment: p.Enrollment}) != e.ID {
			return nil, fmt.Errorf("frozen policy coordinates do not match episode %q", e.ID)
		}
		change := benchmarkChange(plan.Policy.Enrollment)
		if other, ok := changes[change]; ok && other != plan.Group {
			return nil, fmt.Errorf("change %q appears in multiple PR groups", change)
		}
		changes[change] = plan.Group
		plans[plan.Episode] = scoredPlan{episodePlan: plan, policy: p}
	}
	for _, id := range slices.Sorted(maps.Keys(index)) {
		e := index[id]
		if _, ok := plans[id]; !ok && (e.split == "calibration" || e.split == "holdout") {
			return nil, fmt.Errorf("missing frozen schedule for %q", id)
		}
	}
	return plans, nil
}

func scorecardEvidence(input scorecardInput, index map[string]splitEpisode) (map[string]archive, map[string]observedCosts, error) {
	archives, costs := map[string]archive{}, map[string]observedCosts{}
	for _, source := range input.Archives {
		id := episodeID(source)
		if _, duplicate := archives[id]; duplicate || index[id].split != "holdout" {
			return nil, nil, fmt.Errorf("unexpected or duplicate pinned holdout archive %q", id)
		}
		archives[id] = source
	}
	for _, cost := range input.Costs {
		if _, duplicate := costs[cost.Episode]; duplicate || index[cost.Episode].split != "holdout" {
			return nil, nil, fmt.Errorf("unexpected or duplicate holdout cost evidence for %q", cost.Episode)
		}
		costs[cost.Episode] = cost
	}
	return archives, costs, nil
}

func scorecardEpisode(freezeSHA string, plan scoredPlan, cohort cohortPlan, e splitEpisode, archive archive, haveArchive bool, costs observedCosts, haveCosts bool) (scoredEpisode, error) {
	p := plan.policy
	mandatory := len(requiredClosure(p.checks))
	mandatoryMS := *p.Estimate.SelectorMS
	if mandatory > 0 {
		mandatoryMS = plan.Arms[0].Schedules["50"].Selected[mandatory-1].EndMS
	}
	row := scoredEpisode{Episode: e.ID, Group: e.groupID, ArchiveSHA256: e.ArchiveSHA256,
		EvidenceGaps: []string{}, Labels: []scorecardLabel{}, change: benchmarkChange(p.Enrollment),
		pairs: e.Pairs, optional: mandatory < len(p.checks), requiredEstimateMS: mandatoryMS}
	var err error
	if haveCosts {
		row.PaidCostsSHA256, err = jsonDigest(costs)
		if err != nil {
			return row, err
		}
	} else {
		row.EvidenceGaps = append(row.EvidenceGaps, "paid holdout cost evidence missing")
	}
	if haveArchive {
		if err := validateScorecardArchive(archive, e); err != nil {
			return row, err
		}
		for _, check := range archive.Checks {
			reg := p.assertions[check.Identity]
			class := check.Criticality
			if class == "" {
				class = "unknown"
			}
			row.Labels = append(row.Labels, scorecardLabel{Registration: check.Identity,
				Expectation: expectation{row.change, reg.consumer, reg.revision, reg.assertion},
				Pair:        strings.ToLower(p.Enrollment.Snapshot.Provider) + " → " + reg.consumer, Criticality: class, Finding: check.Finding, AttemptCosts: check.RunnerCosts})
		}
	} else {
		row.EvidenceGaps = append(row.EvidenceGaps, "holdout archive missing")
	}
	if haveCosts {
		paid, gaps, err := inspectPaidCosts(p, archive, costs)
		if err != nil {
			return row, err
		}
		row.EvidenceGaps = append(row.EvidenceGaps, gaps...)
		if len(row.EvidenceGaps) == 0 {
			run, err := replayFrozenEpisode(freezeSHA, plan.episodePlan, cohort, p, paid)
			if err != nil {
				return row, err
			}
			row.Replay = &run
		}
	}
	return row, nil
}

func validateScorecardArchive(archive archive, e splitEpisode) error {
	reviewed, err := reviewArchive(archive)
	if err != nil {
		return err
	}
	if reviewed.ArchiveSHA256 != e.ArchiveSHA256 || reviewed.EnrollmentSHA256 != e.EnrollmentSHA256 ||
		reviewed.Cohort != e.Cohort || !reviewed.FeatureCutoff.Equal(e.FeatureCutoff) ||
		reviewed.CompletedAt == nil || (e.CompletedAt != nil && !reviewed.CompletedAt.Equal(*e.CompletedAt)) || len(reviewed.Exclusions) != 0 ||
		!slices.Equal(reviewed.Pairs, e.Pairs) {
		return errors.New("control evidence does not match the pinned holdout archive")
	}
	return nil
}

func validateIndependentPairs(input []reviewedPair, pairs map[string]bool) ([]reviewedPair, error) {
	seen := map[string]bool{}
	result := append([]reviewedPair{}, input...)
	for _, p := range result {
		if seen[p.Pair] || !pairs[p.Pair] || strings.TrimSpace(p.Source) == "" {
			return nil, fmt.Errorf("expected a unique held-out pair and immutable independence review reference for %q", p.Pair)
		}
		seen[p.Pair] = true
	}
	slices.SortFunc(result, func(a, b reviewedPair) int { return strings.Compare(a.Pair, b.Pair) })
	return result, nil
}

func benchmarkChange(enrollment enrollment) string {
	pr := enrollment.PR
	return pullRequest{enrollment.Snapshot.Provider, pr.Number}.key() + "/" + pr.Head
}

func confirmed(label scorecardLabel) bool {
	return label.Finding == live.NewlyExposedFailure
}
