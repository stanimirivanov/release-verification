package benchmark

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

type freezeInput struct {
	Split       splitManifest   `json:"split"`
	Archives    []archive       `json:"archives"`
	Policies    []policyInput   `json:"policies"`
	Calibration []observedCosts `json:"calibrationCosts"`
	Scheduler   schedulerConfig `json:"scheduler"`
}

type splitEpisode struct {
	episode
	groupID string
	split   string
}

func runFreeze(in io.Reader, out io.Writer) error {
	var input freezeInput
	if err := decode(in, &input); err != nil {
		return err
	}
	return writeFreeze(input, out)
}

func writeFreeze(input freezeInput, out io.Writer) error {
	result, err := buildFreeze(input)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func indexSplit(split splitManifest) (map[string]splitEpisode, error) {
	if split.Version != 1 {
		return nil, errors.New("expected a pinned benchmark split")
	}
	episodes := map[string]splitEpisode{}
	var earlier []group
	seenGroups := map[string]bool{}
	for _, group := range split.Groups {
		if group.ID == "" || seenGroups[group.ID] {
			return nil, fmt.Errorf("invalid or duplicate split group %q", group.ID)
		}
		seenGroups[group.ID] = true
		for _, e := range group.Episodes {
			if _, ok := episodes[e.ID]; ok || e.ID == "" || e.FeatureCutoff.IsZero() {
				return nil, fmt.Errorf("invalid or duplicate split episode %q", e.ID)
			}
			switch group.Split {
			case "training", "calibration", "holdout":
				sealed := split.HoldoutSealed && group.Split == "holdout"
				if e.Cohort != "natural" || (e.CompletedAt == nil) != sealed ||
					!slices.Equal(e.History, precedingControls(earlier, e.FeatureCutoff)) {
					return nil, fmt.Errorf("invalid split history for %q", e.ID)
				}
			case "pilot", "seeded", "mixed cohorts", "excluded":
			default:
				return nil, fmt.Errorf("unknown split %q", group.Split)
			}
			episodes[e.ID] = splitEpisode{e, group.ID, group.Split}
		}
		earlier = append(earlier, group)
	}
	return episodes, nil
}

func calibrationInputs(split splitManifest, archives []archive) (map[string]splitEpisode, map[string]archive, error) {
	episodes, err := indexSplit(split)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]archive, len(archives))
	for _, a := range archives {
		id := episodeID(a)
		e, ok := episodes[id]
		if ok && e.split == "holdout" {
			return nil, nil, fmt.Errorf("holdout archive %q must be kept sealed during freeze", id)
		}
		if _, duplicate := byID[id]; duplicate || !ok || (e.split != "training" && e.split != "calibration") {
			return nil, nil, fmt.Errorf("unexpected or duplicate training/calibration archive %q", id)
		}
		reviewed, err := reviewArchive(a)
		if err != nil {
			return nil, nil, err
		}
		if reviewed.ArchiveSHA256 != e.ArchiveSHA256 || reviewed.EnrollmentSHA256 != e.EnrollmentSHA256 ||
			reviewed.Cohort != e.Cohort || !reviewed.FeatureCutoff.Equal(e.FeatureCutoff) ||
			!reviewed.CompletedAt.Equal(*e.CompletedAt) || len(reviewed.Exclusions) != 0 {
			return nil, nil, fmt.Errorf("archive %q does not match the pinned complete control", id)
		}
		byID[id] = a
	}
	for _, e := range episodes {
		if _, ok := byID[e.ID]; !ok && (e.split == "training" || e.split == "calibration") {
			return nil, nil, fmt.Errorf("missing pinned training/calibration archive %q", e.ID)
		}
	}
	return episodes, byID, nil
}

func beforeCutoff(recorded, cutoff time.Time) bool {
	return !recorded.IsZero() && !recorded.After(cutoff)
}

func earliestHoldoutEnrollment(split splitManifest) time.Time {
	var cutoff time.Time
	for _, g := range split.Groups {
		if g.Split != "holdout" {
			continue
		}
		for _, e := range g.Episodes {
			if cutoff.IsZero() || e.FeatureCutoff.Before(cutoff) {
				cutoff = e.FeatureCutoff
			}
		}
	}
	return cutoff
}

type frozenComparison struct {
	Version                int                 `json:"version"`
	SplitSHA256            string              `json:"splitSHA256"`
	SchedulerSHA256        string              `json:"schedulerSHA256"`
	SchedulerProducer      schedulerProvenance `json:"schedulerProducer"`
	SchedulerTimeoutMS     int64               `json:"schedulerTimeoutMilliseconds"`
	FeatureDefinitions     []string            `json:"featureDefinitions"`
	PrimaryCapPercent      int                 `json:"primaryCapPercent"`
	SensitivityCapPercents []int               `json:"sensitivityCapPercents"`
	Decision               decisionRule        `json:"decisionRule"`
	Cohorts                []cohortPlan        `json:"cohorts"`
	Schedules              []episodePlan       `json:"schedules"`
}

type decisionRule struct {
	MinimumRelativeGain float64  `json:"minimumRelativeYieldGain"`
	ConfidenceLevel     float64  `json:"pairedConfidenceLevel"`
	ResamplingUnit      string   `json:"resamplingUnit"`
	AdvanceRequires     []string `json:"advanceRequires"`
	Otherwise           string   `json:"otherwise"`
}

func benchmarkDecisionRule() decisionRule {
	return decisionRule{MinimumRelativeGain: .10, ConfidenceLevel: .95, ResamplingUnit: "PR lineage group",
		AdvanceRequires: []string{"paired absolute yield gain interval above zero", "all policy-required checks scheduled", "all confirmed critical breaks within budget", "every comparator-detected affected change–consumer pair still detected", "sufficient held-out evidence and comparator findings"},
		Otherwise:       "retain deterministic selection"}
}

type cohortPlan struct {
	Cohort      string           `json:"cohort"`
	WorkerClass string           `json:"workerClass"`
	MedianMS    float64          `json:"medianFullControlMilliseconds"`
	Caps        map[string]int64 `json:"caps"`
	comparison
}

type episodePlan struct {
	Episode       string       `json:"episode"`
	Group         string       `json:"group"`
	Cohort        string       `json:"cohort"`
	Split         string       `json:"split"`
	ArchiveSHA256 string       `json:"archiveSHA256"`
	History       []string     `json:"history"`
	Policy        policyInput  `json:"policy"`
	Arms          []armPlan    `json:"arms"`
	Calibration   *controlCost `json:"calibrationFullControl,omitempty"`
}

type controlCost struct {
	observedCosts
	CostMS int64 `json:"paidMilliseconds"`
}

type armPlan struct {
	Arm         string                     `json:"arm"`
	Order       []string                   `json:"order"`
	Fallback    string                     `json:"fallback,omitempty"`
	Schedules   map[string]orderedSchedule `json:"schedules"`
	Calibration map[string]replayResult    `json:"calibrationReplay,omitempty"`
}

func buildFreeze(input freezeInput) (frozenComparison, error) {
	episodes, archives, err := calibrationInputs(input.Split, input.Archives)
	if err != nil {
		return frozenComparison{}, err
	}
	policies := make(map[string]preparedEpisode, len(input.Policies))
	workers := map[string]string{}
	for _, source := range input.Policies {
		e, exists := episodes[source.Episode]
		if _, duplicate := policies[source.Episode]; duplicate || !exists || (e.split != "calibration" && e.split != "holdout") {
			return frozenComparison{}, fmt.Errorf("unexpected or duplicate comparison policy for %q", source.Episode)
		}
		p, err := preparePolicy(source, e)
		if err != nil {
			return frozenComparison{}, fmt.Errorf("episode %q: %w", e.ID, err)
		}
		if class, ok := workers[e.Cohort]; ok && class != p.WorkerClass {
			return frozenComparison{}, fmt.Errorf("cohort %q must use the same worker class", e.Cohort)
		}
		workers[e.Cohort], policies[e.ID] = p.WorkerClass, p
	}
	cutoff := earliestHoldoutEnrollment(input.Split)
	paid := map[string]paidControl{}
	controlCosts := map[string][]int64{}
	for _, source := range input.Calibration {
		e, ok := episodes[source.Episode]
		p, havePolicy := policies[source.Episode]
		if _, duplicate := paid[source.Episode]; duplicate || !ok || !havePolicy || e.split != "calibration" {
			return frozenComparison{}, fmt.Errorf("unexpected or duplicate calibration costs for %q", source.Episode)
		}
		if input.Split.HoldoutSealed && !cutoff.IsZero() && !e.CompletedAt.Before(cutoff) {
			return frozenComparison{}, fmt.Errorf("calibration episode %q must complete before the earliest holdout enrollment (%s)", e.ID, cutoff.Format(time.RFC3339Nano))
		}
		cost, err := prepareCosts(p, archives[e.ID], source)
		if err != nil {
			return frozenComparison{}, fmt.Errorf("episode %q: %w", e.ID, err)
		}
		paid[e.ID] = cost
		controlCosts[e.Cohort] = append(controlCosts[e.Cohort], cost.totalMS)
	}
	for _, e := range episodes {
		if _, ok := policies[e.ID]; !ok && (e.split == "calibration" || e.split == "holdout") {
			return frozenComparison{}, fmt.Errorf("missing comparison policy for %q", e.ID)
		}
		if _, ok := paid[e.ID]; !ok && e.split == "calibration" {
			return frozenComparison{}, fmt.Errorf("missing calibration paid costs for %q", e.ID)
		}
	}
	if len(controlCosts) == 0 {
		return frozenComparison{}, errors.New("no complete calibration controls with cost evidence")
	}

	result := frozenComparison{Version: 1, Cohorts: []cohortPlan{}, Schedules: []episodePlan{}, SchedulerTimeoutMS: input.Scheduler.TimeoutMS,
		PrimaryCapPercent: 50, SensitivityCapPercents: []int{25, 75},
		FeatureDefinitions: []string{
			"declared-dependency/v1: direct capability, shortest declared transitive path, provider-wide, other; ties by estimated paired cost then registration identity",
			"shape-sampling/v1: operation or capability and assertion class; matching groups first in each stable round, unclassified last",
			"recent-failure/v1: last confirmed control complete before the cutoff for the same provider, target and registered assertion version; ties by estimated paired cost then registration identity",
			"argus/v1: owner-calibrated probability per shared estimated millisecond; ties by stable candidate identity",
			"calibration/v1: largest confirmed within-cap yield per paid runner minute at 50%; ties follow declared-dependency, shape-sampling, recent-failure",
		},
		Decision: benchmarkDecisionRule(),
	}
	result.SplitSHA256, err = jsonDigest(input.Split)
	if err != nil {
		return frozenComparison{}, err
	}
	caps := map[string]map[string]int64{}
	for _, group := range input.Split.Groups {
		for _, e := range group.Episodes {
			if _, ok := policies[e.ID]; !ok || caps[e.Cohort] != nil {
				continue
			}
			series := controlCosts[e.Cohort]
			if len(series) == 0 {
				return frozenComparison{}, fmt.Errorf("no calibration costs for cohort %q", e.Cohort)
			}
			median, shares := calibrateCaps(series)
			caps[e.Cohort] = shares
			result.Cohorts = append(result.Cohorts, cohortPlan{Cohort: e.Cohort, WorkerClass: workers[e.Cohort], MedianMS: median, Caps: shares})
		}
	}
	engine, clean, err := pinScheduler(input.Scheduler)
	if err != nil {
		return frozenComparison{}, err
	}
	defer clean()
	result.SchedulerSHA256 = engine.digest
	result.SchedulerProducer = input.Scheduler.schedulerProvenance
	controls := make(map[string]reviewedControl, len(archives))
	for id, archive := range archives {
		controls[id] = reviewedControl{digest: episodes[id].ArchiveSHA256, enrollment: archive.enrollment}
	}
	for _, group := range input.Split.Groups {
		for _, enrolled := range group.Episodes {
			p, ready := policies[enrolled.ID]
			if !ready {
				continue
			}
			e := episodes[enrolled.ID]
			plan, err := planEpisode(engine, p, e, archives, paid[e.ID], caps[e.Cohort], controls, result.SchedulerProducer.ProducerRevision)
			if err != nil {
				return frozenComparison{}, fmt.Errorf("episode %q: %w", e.ID, err)
			}
			result.Schedules = append(result.Schedules, plan)
		}
	}
	for i := range result.Cohorts {
		plan := &result.Cohorts[i]
		plan.comparison, err = compareCalibration(result.Schedules, policies, plan.Cohort)
		if err != nil {
			return frozenComparison{}, err
		}
	}
	return result, nil
}

func planEpisode(engine scheduler, p preparedEpisode, e splitEpisode, archives map[string]archive, paid paidControl, caps map[string]int64, controls map[string]reviewedControl, producer string) (episodePlan, error) {
	orders := orderPolicies(p, e.History, archives)
	learned, fallback, forceFullModel, err := modelOrder(p, e, orders[dependencyArm], controls, producer)
	if err != nil {
		return episodePlan{}, err
	}
	orders[argusArm] = learned
	plan := episodePlan{Episode: e.ID, Group: e.groupID, Cohort: e.Cohort, Split: e.split,
		ArchiveSHA256: e.ArchiveSHA256, History: e.History, Policy: p.policyInput, Arms: []armPlan{}}
	if e.split == "calibration" {
		plan.Calibration = &controlCost{observedCosts: paid.observedCosts, CostMS: paid.totalMS}
	}
	for _, arm := range armNames {
		full := p.DependencyDecision == "full-control"
		choice := armPlan{Arm: arm, Order: orders[arm], Schedules: map[string]orderedSchedule{}}
		if full {
			choice.Fallback = "full-control:dependency-policy"
		}
		if arm == argusArm {
			choice.Fallback, full = fallback, forceFullModel
		}
		if e.split == "calibration" {
			choice.Calibration = map[string]replayResult{}
		}
		for _, share := range capShares {
			schedule, err := engine.schedule(p, choice.Order, caps[share], full)
			if err != nil {
				return episodePlan{}, fmt.Errorf("%s at %s%%: %w", arm, share, err)
			}
			choice.Schedules[share] = schedule
			if e.split == "calibration" {
				replay, err := replayCosts(p, paid, arm, caps[share], schedule)
				if err != nil {
					return episodePlan{}, err
				}
				choice.Calibration[share] = replay
			}
		}
		plan.Arms = append(plan.Arms, choice)
	}
	return plan, nil
}
