package benchmark

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	"github.com/stanimirivanov/release-verification/internal/live"
)

type observedCosts struct {
	Episode     string           `json:"episode"`
	Source      string           `json:"source"`
	WorkerClass string           `json:"workerClass"`
	Setup       map[string]int64 `json:"setupMilliseconds"`
	Selectors   map[string]int64 `json:"selectorMilliseconds"`
}

type paidControl struct {
	observedCosts
	checks   map[string]int64
	findings map[string]string
	totalMS  int64
}

type completedCheck struct {
	ID           string `json:"id"`
	Finding      string `json:"finding"`
	StartMS      int64  `json:"startMilliseconds"`
	CompletedMS  int64  `json:"completedMilliseconds"`
	WithinCap    bool   `json:"withinCap"`
	PairedCostMS int64  `json:"pairedCostMilliseconds"`
	SetupCostMS  int64  `json:"setupMilliseconds"`
}

type replayResult struct {
	SchedulerFallback string           `json:"schedulerFallback,omitempty"`
	Completed         []completedCheck `json:"completed"`
	CostMS            int64            `json:"paidMilliseconds"`
	SelectorMS        int64            `json:"selectorMilliseconds"`
	RequiredCostMS    int64            `json:"requiredMilliseconds"`
	RequiredOver      bool             `json:"requiredOverrun"`
	OverBudget        bool             `json:"overBudget"`
}

func prepareCosts(p preparedEpisode, a archive, cost observedCosts) (paidControl, error) {
	if p.Episode != cost.Episode || p.WorkerClass != cost.WorkerClass || strings.TrimSpace(cost.Source) == "" || len(cost.Setup) != len(p.Estimate.Setup) {
		return paidControl{}, errors.New("paid cost evidence must match the episode, shared worker class and environments")
	}
	if len(cost.Selectors) != len(armNames)+1 {
		return paidControl{}, errors.New("expected observed selector overhead for each arm and full control")
	}
	for _, arm := range append(slices.Clone(armNames), controlArm) {
		if duration, ok := cost.Selectors[arm]; !ok || duration < 0 {
			return paidControl{}, fmt.Errorf("missing or invalid observed selector cost for %q", arm)
		}
	}
	result := paidControl{observedCosts: cost, totalMS: cost.Selectors[controlArm], checks: map[string]int64{}, findings: map[string]string{}}
	for env := range p.Estimate.Setup {
		duration, ok := cost.Setup[env]
		if !ok || duration < 0 || !addCost(&result.totalMS, duration) {
			return paidControl{}, fmt.Errorf("missing or invalid paid setup cost for %q", env)
		}
	}
	for _, row := range a.Checks {
		var duration int64
		for _, attempt := range row.RunnerCosts {
			if !addCost(&duration, *attempt.PaidMilliseconds) {
				return paidControl{}, fmt.Errorf("paid paired cost exceeds supported range for %q", row.Identity)
			}
		}
		if !addCost(&result.totalMS, duration) {
			return paidControl{}, errors.New("full paired-control cost exceeds supported range")
		}
		result.checks[row.Identity], result.findings[row.Identity] = duration, row.Finding
	}
	return result, nil
}

func addCost(total *int64, value int64) bool {
	if value < 0 || math.MaxInt64-value < *total {
		return false
	}
	*total += value
	return true
}

func replayCosts(p preparedEpisode, cost paidControl, arm string, capMS int64, schedule orderedSchedule) (replayResult, error) {
	result := replayResult{Completed: []completedCheck{}, SelectorMS: cost.Selectors[arm], CostMS: cost.Selectors[arm]}
	mandatory := requiredClosure(p.checks)
	used := map[string]bool{}
	for _, step := range schedule.Selected {
		row := p.checks[step.ID]
		setupMS, pairedMS := int64(0), cost.checks[step.ID]
		if !used[row.Environment] {
			setupMS = cost.Setup[row.Environment]
			used[row.Environment] = true
		}
		if !addCost(&result.CostMS, setupMS) {
			return replayResult{}, errors.New("scheduled cost exceeds supported range")
		}
		start := result.CostMS
		if !addCost(&result.CostMS, pairedMS) {
			return replayResult{}, errors.New("scheduled cost exceeds supported range")
		}
		if mandatory[step.ID] {
			result.RequiredCostMS = result.CostMS
		}
		result.Completed = append(result.Completed, completedCheck{ID: step.ID, Finding: cost.findings[step.ID],
			StartMS: start, CompletedMS: result.CostMS, WithinCap: result.CostMS <= capMS,
			PairedCostMS: pairedMS, SetupCostMS: setupMS})
	}
	result.RequiredOver = result.RequiredCostMS > capMS
	result.OverBudget = result.CostMS > capMS
	return result, nil
}

func calibrateCaps(costs []int64) (float64, map[string]int64) {
	slices.Sort(costs)
	left, right := costs[(len(costs)-1)/2], costs[len(costs)/2]
	// Use the two middle values directly so sensitivity caps remain exact when
	// the median is a half millisecond. Dividing first also avoids overflow.
	whole, remainder := left/8+right/8, left%8+right%8
	caps := make(map[string]int64, len(capShares))
	for index, share := range capShares {
		factor := int64(index + 1)
		caps[share] = whole*factor + remainder*factor/8
	}
	return float64(left)/2 + float64(right)/2, caps
}

type comparatorStats struct {
	Identified int64 `json:"confirmedWithinCap"`
	CostMS     int64 `json:"paidMilliseconds"`
}

type expectation struct {
	Change            string `json:"change"`
	Consumer          string `json:"consumer"`
	AssertionRevision string `json:"assertionRevision"`
	Assertion         string `json:"assertion"`
}

type comparison struct {
	Comparator string                     `json:"comparator"`
	Stats      map[string]comparatorStats `json:"deterministicArmsAtPrimaryCap"`
}

func compareCalibration(plans []episodePlan, prepared map[string]preparedEpisode, cohort string) (comparison, error) {
	result := comparison{Stats: map[string]comparatorStats{}}
	var best comparatorStats
	for _, arm := range armNames[:3] {
		found := map[expectation]bool{}
		stats := comparatorStats{}
		for _, entry := range plans {
			if entry.Split != "calibration" || entry.Cohort != cohort {
				continue
			}
			policy := prepared[entry.Episode]
			for _, plan := range entry.Arms {
				if plan.Arm != arm {
					continue
				}
				run := plan.Calibration["50"]
				if !addCost(&stats.CostMS, run.CostMS) {
					return comparison{}, errors.New("calibration runner cost exceeds supported range")
				}
				for _, row := range run.Completed {
					if row.WithinCap && row.Finding == live.NewlyExposedFailure {
						reg := policy.assertions[row.ID]
						found[expectation{benchmarkChange(policy.Enrollment), reg.consumer, reg.revision, reg.assertion}] = true
					}
				}
			}
		}
		stats.Identified = int64(len(found))
		result.Stats[arm] = stats
		if result.Comparator == "" || compareYield(stats, best) > 0 {
			result.Comparator, best = arm, stats
		}
	}
	return result, nil
}

func compareYield(a, b comparatorStats) int {
	if a.CostMS == 0 || b.CostMS == 0 {
		// With no paid runner time, prefer a measured arm; a free isolated
		// fixture does not establish a finite benchmark yield.
		return big.NewInt(a.CostMS).Sign() - big.NewInt(b.CostMS).Sign()
	}
	var left, right big.Int
	left.Mul(big.NewInt(a.Identified), big.NewInt(b.CostMS))
	right.Mul(big.NewInt(b.Identified), big.NewInt(a.CostMS))
	return left.Cmp(&right)
}
