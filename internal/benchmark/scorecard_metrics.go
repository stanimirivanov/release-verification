package benchmark

import (
	"cmp"
	"errors"
	"maps"
	"slices"
)

type changeConsumer struct {
	Change   string `json:"change"`
	Consumer string `json:"consumer"`
	Pair     string `json:"pair"`
}

type recall struct {
	Confirmed int      `json:"confirmed"`
	Detected  int      `json:"detected"`
	Fraction  *float64 `json:"fraction"`
}

type armScore struct {
	ConfirmedExpectations int               `json:"confirmedExpectations"`
	ChangesWithFinding    int               `json:"changesWithFinding"`
	PaidMilliseconds      int64             `json:"paidMilliseconds"`
	YieldPer100Minutes    *float64          `json:"yieldPer100RunnerMinutes"`
	FirstFindings         map[string]int64  `json:"firstFindings"`
	MissedChangeConsumers []changeConsumer  `json:"missedChangeConsumers"`
	RecallByPair          map[string]recall `json:"recallByPair"`
	RecallByCriticality   map[string]recall `json:"recallByCriticality"`
	Fallbacks             int               `json:"fallbackEpisodes"`
	FallbackReasons       map[string]int    `json:"fallbackReasons"`
	FallbackRate          *float64          `json:"fallbackRate"`
	Overruns              int               `json:"overrunEpisodes"`
	OverrunRate           *float64          `json:"overrunRate"`
	RequiredOverruns      int               `json:"requiredOverrunEpisodes"`
	RequiredOverrunRate   *float64          `json:"requiredOverrunRate"`

	detectedPairs map[changeConsumer]bool
}

type scorecardView struct {
	Episodes                int                 `json:"episodes"`
	PRGroups                int                 `json:"prGroups"`
	GroupsWithFinding       int                 `json:"prGroupsWithConfirmedFinding"`
	FullControlMilliseconds int64               `json:"fullControlPaidMilliseconds"`
	AffectedChangeConsumers []changeConsumer    `json:"affectedChangeConsumers"`
	Arms                    map[string]armScore `json:"arms"`
	Gain                    pairedGain          `json:"argusGainOverComparator"`
}

type expectationLabel struct {
	pair        changeConsumer
	criticality string
}

type viewEvidence struct {
	episodes     []scoredEpisode
	labels       map[expectation]expectationLabel
	groupOf      map[string]string
	groupIDs     []string
	groupsBroken map[string]bool
	pairs        map[string]bool
}

func scoreAtCap(rows []scoredEpisode, share string, capMS int64, comparator string, pairs []string) (scorecardCap, error) {
	result := scorecardCap{CapMS: capMS, ByPair: map[string]pairViews{}}
	incompleteGroups := map[string]bool{}
	for _, row := range rows {
		if row.Replay == nil {
			incompleteGroups[row.Group] = true
		}
	}
	var all, headroom []scoredEpisode
	for _, row := range rows {
		if incompleteGroups[row.Group] {
			continue
		}
		all = append(all, row)
		if row.optional && row.requiredEstimateMS < capMS {
			headroom = append(headroom, row)
		}
	}
	var err error
	if result.All, err = scoreForView(all, share, comparator, ""); err != nil {
		return scorecardCap{}, err
	}
	if result.OptionalHeadroom, err = scoreForView(headroom, share, comparator, ""); err != nil {
		return scorecardCap{}, err
	}
	for _, pair := range pairs {
		a, err := scoreForView(all, share, comparator, pair)
		if err != nil {
			return scorecardCap{}, err
		}
		h, err := scoreForView(headroom, share, comparator, pair)
		if err != nil {
			return scorecardCap{}, err
		}
		result.ByPair[pair] = pairViews{All: a, OptionalHeadroom: h}
	}
	return result, nil
}

func evidenceForView(rows []scoredEpisode, onlyPair string) viewEvidence {
	result := viewEvidence{labels: map[expectation]expectationLabel{}, groupOf: map[string]string{}, groupsBroken: map[string]bool{}, pairs: map[string]bool{}}
	groups, broken := map[string]bool{}, map[expectation]bool{}
	for _, row := range rows {
		if onlyPair != "" && !slices.Contains(row.pairs, onlyPair) {
			continue
		}
		result.episodes = append(result.episodes, row)
		result.groupOf[row.change], groups[row.Group] = row.Group, true
		for _, label := range row.Labels {
			if onlyPair != "" && label.Pair != onlyPair {
				continue
			}
			result.pairs[label.Pair] = true
			key := label.Expectation
			class := label.Criticality
			if earlier, ok := result.labels[key]; ok && earlier.criticality != class {
				class = "conflicting"
			}
			result.labels[key] = expectationLabel{changeConsumer{row.change, key.Consumer, label.Pair}, class}
			if confirmed(label) {
				broken[key], result.groupsBroken[row.Group] = true, true
			}
		}
	}
	maps.DeleteFunc(result.labels, func(key expectation, _ expectationLabel) bool { return !broken[key] })
	result.groupIDs = slices.Sorted(maps.Keys(groups))
	return result
}

func scoreForView(rows []scoredEpisode, share, comparator, pair string) (scorecardView, error) {
	evidence := evidenceForView(rows, pair)
	result := scorecardView{Episodes: len(evidence.episodes), PRGroups: len(evidence.groupIDs),
		GroupsWithFinding: len(evidence.groupsBroken), Arms: map[string]armScore{}}
	affected := map[changeConsumer]bool{}
	for _, label := range evidence.labels {
		affected[label.pair] = true
	}
	result.AffectedChangeConsumers = sortedChangeConsumers(affected)
	for _, row := range evidence.episodes {
		if !addCost(&result.FullControlMilliseconds, row.Replay.FullControl.CostMS) {
			return scorecardView{}, errors.New("scorecard full-control cost exceeds supported range")
		}
	}

	groupStats := map[string]map[string]comparatorStats{}
	for i, arm := range armNames {
		score, stats, err := scoreArm(evidence, i, share)
		if err != nil {
			return scorecardView{}, err
		}
		result.Arms[arm], groupStats[arm] = score, stats
	}
	result.Gain = estimatePairedGain(evidence.groupIDs, result.Arms[argusArm], result.Arms[comparator],
		groupStats[argusArm], groupStats[comparator])
	return result, nil
}

func scoreArm(evidence viewEvidence, armIndex int, share string) (armScore, map[string]comparatorStats, error) {
	result := armScore{FirstFindings: map[string]int64{}, RecallByPair: map[string]recall{},
		RecallByCriticality: map[string]recall{}, detectedPairs: map[changeConsumer]bool{}, FallbackReasons: map[string]int{}}
	groupStats := map[string]comparatorStats{}
	found := map[expectation]bool{}
	for _, row := range evidence.episodes {
		arm := row.Replay.Arms[armIndex]
		run := arm.Caps[share]
		stats := groupStats[row.Group]
		if !addCost(&result.PaidMilliseconds, run.CostMS) || !addCost(&stats.CostMS, run.CostMS) {
			return armScore{}, nil, errors.New("scorecard arm runner cost exceeds supported range")
		}
		groupStats[row.Group] = stats
		if run.RequiredOver {
			result.RequiredOverruns++
		}
		if run.OverBudget {
			result.Overruns++
		}
		if arm.Fallback != "" || run.SchedulerFallback != "" {
			result.Fallbacks++
		}
		if arm.Fallback != "" {
			result.FallbackReasons[arm.Fallback]++
		}
		if run.SchedulerFallback != "" {
			result.FallbackReasons[run.SchedulerFallback]++
		}
		byRegistration := make(map[string]scorecardLabel, len(row.Labels))
		for _, label := range row.Labels {
			byRegistration[label.Registration] = label
		}
		for _, check := range run.Completed {
			label := byRegistration[check.ID]
			_, eligible := evidence.labels[label.Expectation]
			if !check.WithinCap || !eligible || !confirmed(label) {
				continue
			}
			found[label.Expectation] = true
			if previous, ok := result.FirstFindings[row.change]; !ok || check.CompletedMS < previous {
				result.FirstFindings[row.change] = check.CompletedMS
			}
		}
	}
	n := len(evidence.episodes)
	result.ConfirmedExpectations = len(found)
	result.ChangesWithFinding = len(result.FirstFindings)
	result.YieldPer100Minutes = benchmarkYield(float64(len(found)), float64(result.PaidMilliseconds))
	result.FallbackRate = fraction(result.Fallbacks, n)
	result.OverrunRate = fraction(result.Overruns, n)
	result.RequiredOverrunRate = fraction(result.RequiredOverruns, n)

	for _, class := range []string{"critical", "non-critical", "unknown", "conflicting"} {
		result.RecallByCriticality[class] = recall{}
	}
	for pair := range evidence.pairs {
		result.RecallByPair[pair] = recall{}
	}
	missed := map[changeConsumer]bool{}
	for key, label := range evidence.labels {
		detected := found[key]
		recordRecall(result.RecallByCriticality, label.criticality, detected)
		recordRecall(result.RecallByPair, label.pair.Pair, detected)
		if detected {
			id := evidence.groupOf[key.Change]
			stats := groupStats[id]
			stats.Identified++
			groupStats[id] = stats
			result.detectedPairs[label.pair] = true
		} else {
			missed[label.pair] = true
		}
	}
	maps.DeleteFunc(missed, func(pair changeConsumer, _ bool) bool { return result.detectedPairs[pair] })
	result.MissedChangeConsumers = sortedChangeConsumers(missed)
	return result, groupStats, nil
}

func sortedChangeConsumers(set map[changeConsumer]bool) []changeConsumer {
	result := slices.AppendSeq([]changeConsumer{}, maps.Keys(set))
	slices.SortFunc(result, func(a, b changeConsumer) int {
		return cmp.Or(cmp.Compare(a.Change, b.Change), cmp.Compare(a.Consumer, b.Consumer), cmp.Compare(a.Pair, b.Pair))
	})
	return result
}

func recordRecall(set map[string]recall, key string, detected bool) {
	r := set[key]
	r.Confirmed++
	if detected {
		r.Detected++
	}
	r.Fraction = fraction(r.Detected, r.Confirmed)
	set[key] = r
}

func fraction(numerator, denominator int) *float64 {
	if denominator == 0 {
		return nil
	}
	v := float64(numerator) / float64(denominator)
	return &v
}

func benchmarkYield(findings, paidMS float64) *float64 {
	if paidMS == 0 {
		return nil
	}
	rate := findings * 6_000_000 / paidMS
	return &rate
}
