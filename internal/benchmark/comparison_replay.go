package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

type comparisonReplayInput struct {
	Freeze       json.RawMessage `json:"freeze"`
	FreezeSHA256 string          `json:"freezeSHA256"`
	Archive      archive         `json:"archive"`
	Costs        observedCosts   `json:"costs"`
}

type comparisonReplay struct {
	Version       int         `json:"version"`
	FreezeSHA256  string      `json:"freezeSHA256"`
	ArchiveSHA256 string      `json:"archiveSHA256"`
	Episode       string      `json:"episode"`
	Group         string      `json:"group"`
	Cohort        string      `json:"cohort"`
	FullControl   controlCost `json:"fullControl"`
	Arms          []armReplay `json:"arms"`
}

type armReplay struct {
	Arm      string                  `json:"arm"`
	Fallback string                  `json:"fallback,omitempty"`
	Caps     map[string]replayResult `json:"caps"`
}

func runReplay(in io.Reader, out io.Writer) error {
	var input comparisonReplayInput
	if err := decode(in, &input); err != nil {
		return err
	}
	result, err := buildComparisonReplay(input)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func buildComparisonReplay(input comparisonReplayInput) (comparisonReplay, error) {
	frozen, err := readComparisonFreeze(input.Freeze, input.FreezeSHA256)
	if err != nil {
		return comparisonReplay{}, err
	}
	id := episodeID(input.Archive)
	index := slices.IndexFunc(frozen.Schedules, func(e episodePlan) bool { return e.Episode == id && e.Split == "holdout" })
	if index < 0 {
		return comparisonReplay{}, errors.New("episode does not appear in the pinned holdout archive list")
	}
	plan := frozen.Schedules[index]
	reviewed, err := reviewArchive(input.Archive)
	if err != nil {
		return comparisonReplay{}, err
	}
	if len(reviewed.Exclusions) != 0 || reviewed.ArchiveSHA256 != plan.ArchiveSHA256 {
		return comparisonReplay{}, errors.New("control evidence does not match the pinned holdout archive")
	}
	p, err := preparePolicy(plan.Policy, splitEpisode{episode: reviewed, split: plan.Split, groupID: plan.Group})
	if err != nil {
		return comparisonReplay{}, err
	}
	cohort := slices.IndexFunc(frozen.Cohorts, func(c cohortPlan) bool { return c.Cohort == plan.Cohort })
	if cohort < 0 || len(plan.Arms) != len(armNames) {
		return comparisonReplay{}, errors.New("missing frozen caps or arm plans")
	}
	if err := verifyFrozenEpisode(plan, frozen.Cohorts[cohort], p); err != nil {
		return comparisonReplay{}, err
	}
	return replayFrozenEpisode(input.FreezeSHA256, plan, frozen.Cohorts[cohort], p, input.Archive, input.Costs)
}

func readComparisonFreeze(raw json.RawMessage, expectedSHA256 string) (frozenComparison, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return frozenComparison{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(compact.Bytes()))
	if digest != expectedSHA256 {
		return frozenComparison{}, errors.New("benchmark freeze does not match pinned SHA-256")
	}
	var frozen frozenComparison
	if err := decode(&compact, &frozen); err != nil {
		return frozenComparison{}, err
	}
	if frozen.Version != 1 || !frozen.SchedulerProducer.valid() || !sha256Text(frozen.SchedulerSHA256) {
		return frozenComparison{}, errors.New("expected a versioned benchmark freeze with pinned Argus scheduler provenance")
	}
	return frozen, nil
}

// Verify all frozen schedules, including required coverage, before joining paid observations.
func verifyFrozenEpisode(plan episodePlan, cohort cohortPlan, p preparedEpisode) error {
	if len(plan.Arms) != len(armNames) {
		return errors.New("missing frozen arm plans")
	}
	for i, choice := range plan.Arms {
		if choice.Arm != armNames[i] {
			return errors.New("unexpected arm in the frozen schedule")
		}
		for _, share := range capShares {
			capMS, haveCap := cohort.Caps[share]
			schedule, haveSchedule := choice.Schedules[share]
			if !haveCap || !haveSchedule || capMS < 0 {
				return errors.New("missing frozen cap or schedule")
			}
			req := makeScheduleRequest(p, choice.Order, capMS, schedule.FallbackReason == "abstention")
			if err := verifySchedule(req, schedule, p.checks); err != nil {
				return err
			}
		}
	}
	return nil
}

func replayFrozenEpisode(digest string, plan episodePlan, cohort cohortPlan, p preparedEpisode, archive archive, costs observedCosts) (comparisonReplay, error) {
	paid, err := prepareCosts(p, archive, costs)
	if err != nil {
		return comparisonReplay{}, err
	}
	result := comparisonReplay{Version: 1, FreezeSHA256: digest, ArchiveSHA256: plan.ArchiveSHA256,
		Episode: plan.Episode, Group: plan.Group, Cohort: plan.Cohort,
		FullControl: controlCost{observedCosts: paid.observedCosts, CostMS: paid.totalMS}, Arms: []armReplay{}}
	for _, choice := range plan.Arms {
		arm := armReplay{Arm: choice.Arm, Fallback: choice.Fallback, Caps: map[string]replayResult{}}
		for _, share := range capShares {
			schedule := choice.Schedules[share]
			run, err := replayCosts(p, paid, choice.Arm, cohort.Caps[share], schedule)
			if err != nil {
				return comparisonReplay{}, err
			}
			if schedule.FallbackReason == "optimizer-limit" {
				run.SchedulerFallback = "full-control:optimizer-limit"
			}
			arm.Caps[share] = run
		}
		result.Arms = append(result.Arms, arm)
	}
	return result, nil
}
