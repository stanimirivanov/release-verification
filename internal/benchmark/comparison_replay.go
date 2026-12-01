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
	var compact bytes.Buffer
	if err := json.Compact(&compact, input.Freeze); err != nil {
		return comparisonReplay{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(compact.Bytes()))
	if digest != input.FreezeSHA256 {
		return comparisonReplay{}, errors.New("benchmark freeze does not match pinned SHA-256")
	}
	var frozen frozenComparison
	if err := decode(&compact, &frozen); err != nil {
		return comparisonReplay{}, err
	}
	if frozen.Version != 1 || !frozen.SchedulerProducer.valid() || !sha256Text(frozen.SchedulerSHA256) {
		return comparisonReplay{}, errors.New("expected a versioned benchmark freeze with pinned Argus scheduler provenance")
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
	paid, err := prepareCosts(p, input.Archive, input.Costs)
	if err != nil {
		return comparisonReplay{}, err
	}
	result := comparisonReplay{Version: 1, FreezeSHA256: digest, ArchiveSHA256: reviewed.ArchiveSHA256,
		Episode: id, Group: plan.Group, Cohort: plan.Cohort,
		FullControl: controlCost{observedCosts: paid.observedCosts, CostMS: paid.totalMS}, Arms: []armReplay{}}
	for i, choice := range plan.Arms {
		if choice.Arm != armNames[i] {
			return comparisonReplay{}, errors.New("unexpected arm in the frozen schedule")
		}
		arm := armReplay{Arm: choice.Arm, Fallback: choice.Fallback, Caps: map[string]replayResult{}}
		for _, share := range capShares {
			capMS, haveCap := frozen.Cohorts[cohort].Caps[share]
			schedule, haveSchedule := choice.Schedules[share]
			if !haveCap || !haveSchedule || capMS < 0 {
				return comparisonReplay{}, errors.New("missing frozen cap or schedule")
			}
			req := makeScheduleRequest(p, choice.Order, capMS, schedule.FallbackReason == "abstention")
			if err := verifySchedule(req, schedule, p.checks); err != nil {
				return comparisonReplay{}, err
			}
			run, err := replayCosts(p, paid, choice.Arm, capMS, schedule)
			if err != nil {
				return comparisonReplay{}, err
			}
			arm.Caps[share] = run
		}
		result.Arms = append(result.Arms, arm)
	}
	return result, nil
}
